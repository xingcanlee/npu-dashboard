package model

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

var lastIDNano atomic.Int64

// NewID returns a fresh identifier with the given prefix.
func NewID(prefix string) string {
	for {
		prev := lastIDNano.Load()
		next := time.Now().UnixNano()
		if next <= prev {
			next = prev + 1
		}
		if lastIDNano.CompareAndSwap(prev, next) {
			return prefix + "-" + strconv.FormatInt(next, 36)
		}
	}
}

// Now returns the current time as RFC 3339, the format stored in the
// config and in statuses.
func Now() string {
	return time.Now().Format(time.RFC3339)
}

// ValidateKeyPath trims path, makes it absolute and checks that it names a
// readable file. An empty path stays empty.
func ValidateKeyPath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", errors.New("SSH 私钥路径无效")
	}
	st, err := os.Stat(abs)
	if err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("SSH 私钥不存在: %s", abs)
	}
	return abs, nil
}
