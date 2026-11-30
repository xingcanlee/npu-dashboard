package remote

import (
	"context"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"npu-dashboard/internal/model"
	"npu-dashboard/internal/openssh"
)

const defaultPoolIdleTTL = 3 * time.Minute

type poolKey struct {
	DeviceID            string
	Host                string
	Port                int
	Username            string
	KeyPath             string
	ExpectedFingerprint string
}

func makePoolKey(device model.Device) poolKey {
	return poolKey{
		DeviceID:            device.ID,
		Host:                device.Host,
		Port:                device.Port,
		Username:            device.Username,
		KeyPath:             device.KeyPath,
		ExpectedFingerprint: device.HostKeyFingerprint,
	}
}

type poolEntry struct {
	key      poolKey
	client   *ssh.Client
	mu       sync.Mutex
	lastUsed time.Time
	closed   bool
}

func (e *poolEntry) touch(now time.Time) {
	e.mu.Lock()
	e.lastUsed = now
	e.mu.Unlock()
}

func (e *poolEntry) isExpired(now time.Time, ttl time.Duration) bool {
	e.mu.Lock()
	expired := e.closed || (ttl > 0 && now.Sub(e.lastUsed) >= ttl)
	e.mu.Unlock()
	return expired
}

func (e *poolEntry) close() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.closed = true
	cli := e.client
	e.mu.Unlock()
	if cli != nil {
		_ = cli.Close()
	}
}

// Pool caches persistent *ssh.Client connections per device for key-based
// probes, reducing repeated TCP/SSH handshakes across 60+ node sweeps.
type Pool struct {
	idleTTL   time.Duration
	mu        sync.Mutex
	entries   map[poolKey]*poolEntry
	dialLocks map[poolKey]*sync.Mutex
	closed    bool
	stopCh    chan struct{}
	closeOnce sync.Once
}

// NewPool creates an SSH connection pool with idle eviction after idleTTL
// (defaults to 3 minutes when <= 0).
func NewPool(idleTTL time.Duration) *Pool {
	if idleTTL <= 0 {
		idleTTL = defaultPoolIdleTTL
	}
	p := &Pool{
		idleTTL:   idleTTL,
		entries:   map[poolKey]*poolEntry{},
		dialLocks: map[poolKey]*sync.Mutex{},
		stopCh:    make(chan struct{}),
	}
	go p.reapLoop()
	return p
}

func (p *Pool) reapLoop() {
	interval := time.Minute
	if p.idleTTL < interval && p.idleTTL > 0 {
		interval = p.idleTTL / 2
		if interval < 20*time.Millisecond {
			interval = 20 * time.Millisecond
		}
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-p.stopCh:
			return
		case now := <-ticker.C:
			p.evictExpired(now)
		}
	}
}

func (p *Pool) evictExpired(now time.Time) {
	p.mu.Lock()
	var stale []*poolEntry
	for k, e := range p.entries {
		if e.isExpired(now, p.idleTTL) {
			delete(p.entries, k)
			stale = append(stale, e)
		}
	}
	p.mu.Unlock()
	for _, e := range stale {
		e.close()
	}
}

func (p *Pool) dialLockFor(k poolKey) *sync.Mutex {
	p.mu.Lock()
	defer p.mu.Unlock()
	lk, ok := p.dialLocks[k]
	if !ok {
		lk = &sync.Mutex{}
		p.dialLocks[k] = lk
	}
	return lk
}

// ConnectDevice returns a reusable pooled Client for key-based devices or an
// OpenSSH profile client when SSHProfile.Alias is set.
func (p *Pool) ConnectDevice(ctx context.Context, device model.Device) (Client, error) {
	if p == nil {
		return ConnectDevice(ctx, device)
	}
	if device.SSHProfile.Alias != "" {
		if err := openssh.ValidateProfile(device.SSHProfile); err != nil {
			return nil, err
		}
		return profileClient{device.SSHProfile}, nil
	}
	signer, err := LoadSigner(device.KeyPath)
	if err != nil {
		return nil, err
	}
	k := makePoolKey(device)
	entry, reused, err := p.acquire(ctx, k, device, signer)
	if err != nil {
		return nil, err
	}
	return &pooledClient{
		pool:   p,
		key:    k,
		device: device,
		signer: signer,
		entry:  entry,
		reused: reused,
	}, nil
}

func (p *Pool) acquire(ctx context.Context, k poolKey, device model.Device, signer ssh.Signer) (*poolEntry, bool, error) {
	now := time.Now()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, false, NewError("network", "SSH 连接池已关闭", nil)
	}
	if existing, ok := p.entries[k]; ok {
		if !existing.isExpired(now, p.idleTTL) {
			existing.touch(now)
			p.mu.Unlock()
			return existing, true, nil
		}
		delete(p.entries, k)
		p.mu.Unlock()
		existing.close()
	} else {
		p.mu.Unlock()
	}

	dl := p.dialLockFor(k)
	dl.Lock()
	defer dl.Unlock()

	now = time.Now()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, false, NewError("network", "SSH 连接池已关闭", nil)
	}
	if existing, ok := p.entries[k]; ok {
		if !existing.isExpired(now, p.idleTTL) {
			existing.touch(now)
			p.mu.Unlock()
			return existing, true, nil
		}
		delete(p.entries, k)
		p.mu.Unlock()
		existing.close()
	} else {
		p.mu.Unlock()
	}

	client, _, err := DialSSH(ctx, device, []ssh.AuthMethod{ssh.PublicKeys(signer)}, "", 8*time.Second)
	if err != nil {
		return nil, false, err
	}
	entry := &poolEntry{
		key:      k,
		client:   client,
		lastUsed: time.Now(),
	}

	var replaced []*poolEntry
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = client.Close()
		return nil, false, NewError("network", "SSH 连接池已关闭", nil)
	}
	if k.DeviceID != "" {
		for ek, ev := range p.entries {
			if ek.DeviceID == k.DeviceID {
				delete(p.entries, ek)
				replaced = append(replaced, ev)
			}
		}
	}
	p.entries[k] = entry
	p.mu.Unlock()

	for _, old := range replaced {
		old.close()
	}
	return entry, false, nil
}

func (p *Pool) evictEntry(k poolKey, target *poolEntry) {
	p.mu.Lock()
	cur, ok := p.entries[k]
	if ok && cur == target {
		delete(p.entries, k)
	}
	p.mu.Unlock()
	if target != nil {
		target.close()
	}
}

// EvictDevice closes and removes all pooled connections belonging to deviceID.
func (p *Pool) EvictDevice(deviceID string) {
	if p == nil || deviceID == "" {
		return
	}
	p.mu.Lock()
	var doomed []*poolEntry
	for k, e := range p.entries {
		if k.DeviceID == deviceID {
			delete(p.entries, k)
			doomed = append(doomed, e)
		}
	}
	p.mu.Unlock()
	for _, e := range doomed {
		e.close()
	}
}

// Close stops the background reaper and closes all pooled SSH connections.
func (p *Pool) Close() error {
	if p == nil {
		return nil
	}
	p.closeOnce.Do(func() {
		close(p.stopCh)
	})
	p.mu.Lock()
	p.closed = true
	doomed := make([]*poolEntry, 0, len(p.entries))
	for k, e := range p.entries {
		delete(p.entries, k)
		doomed = append(doomed, e)
	}
	p.mu.Unlock()
	for _, e := range doomed {
		e.close()
	}
	return nil
}

type pooledClient struct {
	pool   *Pool
	key    poolKey
	device model.Device
	signer ssh.Signer
	entry  *poolEntry
	reused bool
}

func (c *pooledClient) Run(ctx context.Context, command string, timeout time.Duration) (string, string, error) {
	stdout, stderr, err := RunRemote(ctx, c.entry.client, command, timeout)
	if err == nil {
		c.entry.touch(time.Now())
		return stdout, stderr, nil
	}

	c.pool.evictEntry(c.key, c.entry)
	kind := ErrorKind(err)
	if !c.reused || ctx.Err() != nil || kind == "hostkey" || kind == "auth" {
		return stdout, stderr, err
	}

	// Reused socket may have gone stale on the server/NAT side; dial fresh once.
	fresh, _, dialErr := c.pool.acquire(ctx, c.key, c.device, c.signer)
	if dialErr != nil {
		return "", "", dialErr
	}
	c.entry = fresh
	c.reused = false

	stdout, stderr, err = RunRemote(ctx, c.entry.client, command, timeout)
	if err != nil {
		c.pool.evictEntry(c.key, c.entry)
		return stdout, stderr, err
	}
	c.entry.touch(time.Now())
	return stdout, stderr, nil
}

func (c *pooledClient) Close() error {
	if c.entry != nil {
		c.entry.touch(time.Now())
	}
	return nil
}
