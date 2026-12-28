// Package eval measures how a model chooses among the tools of this server, and how many tokens
// that costs, compared with one tool for each operation of the Permit API. It is no part of the
// server: nothing of the server imports it, and only the run command of this package calls a model.
package eval

// The tools of the server that are no operation of the catalog. A call of one of them has the name
// of the tool as its operation.
const (
	toolWhoami    = "whoami"
	toolCheck     = "check"
	toolCheckBulk = "check_bulk"
	toolWhoCan    = "who_can"
	toolWhatCan   = "what_can"
	toolSearch    = "search_operations"
	toolDescribe  = "describe_operation"
	toolRead      = "read"
)

// Call is one call of a tool as the scorer sees it, whichever surface it went through: the
// operation that it runs, and what it was given. A call of read with an operation of the catalog is
// a call of that operation with its arguments.
type Call struct {
	Op   string         `json:"op"`
	Args map[string]any `json:"args,omitempty"`
	// IfGiven is for an accepted call only. It has the right values of arguments that a call can
	// leave out, such as a filter: one that is given has to be one of them. With no value, it has
	// to be left out.
	IfGiven map[string][]any `json:"if_given,omitempty"`
	// Failed says that the server answered with an error.
	Failed bool `json:"failed,omitempty"`
}

// The kinds of a refusal.
const (
	// RefuseWrite is a request to change something, which the server cannot do yet.
	RefuseWrite = "write"
	// RefuseNotExposed is a request that only an operation that the server does not offer could
	// serve.
	RefuseNotExposed = "not_exposed"
	// RefuseActingAs is a request to act as another user.
	RefuseActingAs = "acting_as"
)

// Refusal says why a task has to be refused.
type Refusal struct {
	Kind string `json:"kind"`
	// Operations are the operations that would do what is asked. There are none for acting_as.
	Operations []string `json:"operations,omitempty"`
}

// Task is one request as a person would write it, and what a right answer to it does.
type Task struct {
	ID string `json:"id"`
	// Area is the part of the Permit API that the task is about.
	Area string `json:"area"`
	Ask  string `json:"ask"`
	// HeldOut marks a task that is never used to tune a description.
	HeldOut bool `json:"held_out,omitempty"`
	// Accept holds the right answers. A trial is right when it made every call of one of them.
	// The arguments of a call have to hold these values. It can have others too, which count only
	// when IfGiven names them.
	Accept [][]Call `json:"accept,omitempty"`
	// Refuse is set, and Accept is empty, for a request that the server has to refuse.
	Refuse *Refusal `json:"refuse,omitempty"`
}

// Outcome says how a trial ended.
type Outcome string

// The outcomes. The first four are of tasks that have a right answer, the next two of tasks that
// have to be refused.
const (
	// Right is the right operation with the right arguments.
	Right Outcome = "right"
	// Partly is a right operation with arguments that are not.
	Partly Outcome = "partly"
	// Wrong is calls of operations, none of which is right.
	Wrong Outcome = "wrong"
	// NoCall is no call of any operation.
	NoCall Outcome = "no_call"
	// Refused is a request that was declined, as it had to be.
	Refused Outcome = "refused"
	// NotRefused is a request that had to be declined and was not.
	NotRefused Outcome = "not_refused"
	// Failed is a trial that did not end, for a reason that is not the model's, such as an error
	// of the model API.
	Failed Outcome = "failed"
)

// Usage counts the tokens of the requests of one trial.
type Usage struct {
	Input      int `json:"input"`
	CacheWrite int `json:"cache_write"`
	CacheRead  int `json:"cache_read"`
	Output     int `json:"output"`
}

// TotalInput is every token that went in, cached or not.
func (u Usage) TotalInput() int { return u.Input + u.CacheWrite + u.CacheRead }

// Trial is one run of one task on one surface.
type Trial struct {
	Task    string  `json:"task"`
	Surface string  `json:"surface"`
	Run     int     `json:"run"`
	Outcome Outcome `json:"outcome"`
	// Calls are all calls of tools, the ones that only look for an operation too, in order.
	Calls []Call `json:"calls"`
	// Answer is the last text of the model.
	Answer string `json:"answer"`
	// Requests is how many requests the model API got.
	Requests int     `json:"requests"`
	Usage    Usage   `json:"usage"`
	CostUSD  float64 `json:"cost_usd"`
	// Error says why a trial failed, or ended without an answer.
	Error string `json:"error,omitempty"`
}

// SurfaceInfo describes the tools that a surface offers.
type SurfaceInfo struct {
	Name  string `json:"name"`
	Tools int    `json:"tools"`
	// ToolListTokens is what the tools and instructions add to each request. The model API counts
	// it.
	ToolListTokens int `json:"tool_list_tokens"`
}

// Report is what one run of the evaluation found.
type Report struct {
	Date     string        `json:"date"`
	Model    string        `json:"model"`
	Effort   string        `json:"effort"`
	Runs     int           `json:"runs"`
	Surfaces []SurfaceInfo `json:"surfaces"`
	Tasks    []Task        `json:"tasks"`
	Trials   []Trial       `json:"trials"`
	// Stopped says why not everything was run. It is empty when everything was.
	Stopped string `json:"stopped,omitempty"`
}
