package schema

import "time"

// The decisions a selection takes for a step.
const (
	DecisionAffected   = "affected"
	DecisionNarrowed   = "narrowed"
	DecisionUnaffected = "unaffected"
	DecisionFull       = "full"
)

// LastPass is the Since of a selection measured, per task, from the tree of that task's last passing run on this machine.
const LastPass = "last pass"

// Selection is how a run chose its steps from the files changed since a revision, or since each task's LastPass,
// written into report.json.
type Selection struct {
	Since       string          `json:"since"`
	Base        string          `json:"base,omitempty"`
	Changed     int             `json:"changed"`
	ChangedHash string          `json:"changed_hash"`
	All         string          `json:"all,omitempty"`
	Forced      bool            `json:"forced"`
	Trust       int             `json:"trust"`
	Steps       []StepSelection `json:"steps"`
}

// StepSelection is the decision for one step of the configuration and the rule that took it; Units are the units a
// narrowed step runs and Unaffected the units it leaves out, which never count as passed.
type StepSelection struct {
	ID         string   `json:"id"`
	Decision   string   `json:"decision"`
	Rule       string   `json:"rule"`
	Units      []string `json:"units,omitempty"`
	Unaffected []string `json:"unaffected,omitempty"`
	Streak     int      `json:"streak"`
	Selector   string   `json:"selector,omitempty"`
}

// PassSchema is the version of a task's last pass record.
const PassSchema = 1

// Pass is .shinsoku/passed/<gate>/<task>.json: the tree a task last passed on in full here, the Key of its definition and
// toolchain then, Reads (the digest of each variable each package's tests read), Env (the inherited environment) and Blind (-count=1).
type Pass struct {
	Schema int                          `json:"schema"`
	Gate   string                       `json:"gate"`
	Step   string                       `json:"step"`
	Run    string                       `json:"run"`
	Tree   string                       `json:"tree"`
	Key    string                       `json:"key"`
	Files  map[string]string            `json:"files"`
	Replay *Replay                      `json:"replay,omitempty"`
	Reads  map[string]map[string]string `json:"reads,omitempty"`
	Env    string                       `json:"env,omitempty"`
	Blind  bool                         `json:"blind,omitempty"`
}

// Replay is what go test's cache keyed the pass on: the go version, cache and GOFLAGS, each go test call, and a stamp of every
// build input outside the files of the pass, so an unchanged tree can prove go test would replay it.
type Replay struct {
	GoVersion string            `json:"go_version"`
	GoCache   string            `json:"go_cache"`
	GoFlags   []string          `json:"go_flags,omitempty"`
	Calls     []ReplayCall      `json:"calls"`
	Stamps    map[string]string `json:"stamps"`
}

// ReplayCall is one go test call of a pass: the test binary arguments, the TMPDIR and directory it runs with, and its packages.
type ReplayCall struct {
	Args     []string        `json:"args"`
	Tmp      string          `json:"tmp"`
	Dir      string          `json:"dir"`
	Packages []ReplayPackage `json:"packages"`
}

// ReplayPackage is one package of a call: its directory, its module, GOPATH or GOROOT tree, and the action ID of its
// test binary's link ("" without test files).
type ReplayPackage struct {
	Path   string `json:"path"`
	Dir    string `json:"dir"`
	Root   string `json:"root"`
	LinkID string `json:"link_id,omitempty"`
}

// LedgerSchema is the version of a shadow ledger line.
const LedgerSchema = 1

// The verdicts of a shadow comparison: the selection agreed, missed a failure, failed alone, disagreed once and not again,
// or could not be judged because a side was cancelled, timed out, stopped or left no results.
const (
	VerdictAgree    = "agree"
	VerdictMiss     = "miss"
	VerdictDiffer   = "differ"
	VerdictFlaky    = "flaky"
	VerdictUnproven = "unproven"
)

// ShadowEntry is one line of .shinsoku/shadow/ledger.jsonl: a selected run and a full run of the same tree, compared step by step.
type ShadowEntry struct {
	Schema      int          `json:"schema"`
	Time        time.Time    `json:"time"`
	Gate        string       `json:"gate"`
	Commit      string       `json:"commit"`
	Tree        string       `json:"tree,omitempty"`
	Base        string       `json:"base"`
	Since       string       `json:"since"`
	Changed     int          `json:"changed"`
	ChangedHash string       `json:"changed_hash"`
	SelectedRun string       `json:"selected_run"`
	FullRun     string       `json:"full_run"`
	Steps       []ShadowStep `json:"steps"`
}

// ShadowStep is the comparison of one step of the configuration: what the selection decided, both outcomes, the verdict and the wall it saved.
type ShadowStep struct {
	ID             string `json:"id"`
	Selected       bool   `json:"selected"`
	Decision       string `json:"decision"`
	SelectedStatus Status `json:"selected_status"`
	FullStatus     Status `json:"full_status"`
	Verdict        string `json:"verdict"`
	Reason         string `json:"reason,omitempty"`
	SavedMS        int64  `json:"saved_ms"`
	Selector       string `json:"selector,omitempty"`
}
