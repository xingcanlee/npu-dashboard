// Package skills embeds the npudash Agent Skill directory so the binary
// can install and keep the skill version-locked with npudash.
package skills

import "embed"

// Bundle embeds skills/npudash including SKILL.md and references/.
//
//go:embed all:npudash
var Bundle embed.FS
