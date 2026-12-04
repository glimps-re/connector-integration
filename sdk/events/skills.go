package events

// SkillsEvent publishes the skills of an agent: the prompts (markdown files) that drive its method, for the console
// to show them. The agent sends it at start; the manager keeps the latest.
type SkillsEvent struct {
	Time    int64   `json:"time" desc:"unix timestamp, in seconds"`
	Version string  `json:"version,omitempty" desc:"digest of the content of every skill, to tell two sets apart"`
	Skills  []Skill `json:"skills" validate:"dive"`
}

// Skill is one skill of an agent: its name, its description (when to use it) and its files.
type Skill struct {
	Name        string      `json:"name" validate:"required" desc:"name of the skill, from its SKILL.md"`
	Description string      `json:"description,omitempty" desc:"what the skill does and when the agent uses it"`
	Files       []SkillFile `json:"files" validate:"dive" desc:"SKILL.md first, then the references of the skill"`
}

// SkillFile is one markdown file of a skill.
type SkillFile struct {
	Path    string `json:"path" validate:"required" desc:"path inside the skill folder, e.g. SKILL.md or references/engines.md"`
	Content string `json:"content" desc:"markdown content of the file"`
}
