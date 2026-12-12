package model

type Plan struct {
	Acceptance string   `json:"acceptance,omitempty"`
	Thread     string   `json:"thread,omitempty"`
	Blocker    string   `json:"blocker,omitempty"`
	FollowUpBy string   `json:"follow_up_by,omitempty"`
	DependsOn  []string `json:"depends_on,omitempty" jsonschema:"Prerequisite task IDs in this project"`
}

type Record struct {
	Key          string `json:"key" jsonschema:"Stable identifier for this item within the task. Reuse on retry."`
	Kind         string `json:"kind" jsonschema:"source, decision, approval, proof or linear"`
	Source       string `json:"source" jsonschema:"Durable reference to the source or human message"`
	Text         string `json:"text"`
	Date         string `json:"date,omitempty" jsonschema:"YYYY-MM-DD"`
	Locator      string `json:"locator,omitempty" jsonschema:"Recording position, message ID or page"`
	Format       string `json:"format,omitempty" jsonschema:"original or transcript"`
	By           string `json:"by,omitempty" jsonschema:"Human who decided or approved"`
	Stage        string `json:"stage,omitempty" jsonschema:"Approval: implementation or release. Proof: local, main, dev or partner-uat."`
	Target       string `json:"target,omitempty" jsonschema:"Scope or deployment target"`
	Candidate    string `json:"candidate,omitempty" jsonschema:"Exact build, version or commit"`
	Scenario     string `json:"scenario,omitempty"`
	Result       string `json:"result,omitempty" jsonschema:"Approval: granted or revoked. Proof: passed or failed."`
	SourceID     string `json:"source_id,omitempty"`
	SourceStatus string `json:"source_status,omitempty"`
	SourceOwner  string `json:"source_owner,omitempty"`
	SourceTime   string `json:"source_time,omitempty"`
}

type Handoff struct {
	Task    Task     `json:"task"`
	Plan    Plan     `json:"plan"`
	Blocks  []string `json:"blocks"`
	Records []Record `json:"records"`
}

type HandoffChange struct {
	Version int64   `json:"version"`
	Plan    *Plan   `json:"plan,omitempty"`
	Record  *Record `json:"record,omitempty"`
}
