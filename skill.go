// Package tg exposes repository assets embedded into the tg binary.
package tg

import _ "embed"

// SkillMarkdown is the bundled agent skill document (SKILL.md) for this
// version of tg.
//
//go:embed SKILL.md
var SkillMarkdown string
