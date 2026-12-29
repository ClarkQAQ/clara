// Package appwire defines the Clara Code ACP extensions and the device protocol.
package appwire

import "encoding/json"

const (
	Version                     = 1
	ExecutionCapability         = Namespace + "executionSteps"
	Namespace                   = "dev.claracode/"
	Prefix                      = "_" + Namespace
	Capability                  = Namespace + "extensions"
	QuestionCapability          = Namespace + "questionGroups"
	MessageCapability           = Namespace + "messageHistory"
	PendingCapability           = Namespace + "pendingSummary"
	PromptSuggestionsCapability = Namespace + "promptSuggestions"
	PromptSuggestionPending     = Namespace + "promptSuggestionPending"
	PromptSuggestionKey         = Namespace + "promptSuggestion"
	QuestionGroup               = Namespace + "questionGroup"
	QuestionResponse            = Namespace + "questionResponse"
	PlanCapability              = Namespace + "planWorkflow"
	RuntimeCapability           = Namespace + "runtimeMode"
	ModelChangeKey              = Namespace + "modelChange"
	ImageFilenames              = Namespace + "imageFilenames"
	ApprovePlan                 = Namespace + "approvePlan"
	ResumePlan                  = Namespace + "resumePlan"
	PlanModeAfterApproval       = Namespace + "planModeAfterApproval"
	PlanApprovalPrompt          = "Please implement the plan."
)

type Workspace struct {
	Root   string `json:"root"`
	Cwd    string `json:"cwd"`
	Branch string `json:"branch"`
	Git    bool   `json:"git"`
}

type Selection struct {
	Cloud            bool   `json:"cloud,omitempty"`
	PlanModelDefault bool   `json:"planModelDefault,omitempty"`
	RuntimeMode      string `json:"runtimeMode,omitempty"`
	Provider         string `json:"provider"`
	Model            string `json:"model"`
	Effort           string `json:"effort"`
	PlanEffort       string `json:"planEffort"`
}

// ModelChange belongs immediately before the submitted turn.
type ModelChange struct {
	TurnID    string    `json:"turnId,omitempty"`
	AfterTurn int       `json:"afterTurn"`
	AfterFork bool      `json:"afterFork,omitempty"`
	Previous  Selection `json:"previous"`
	Current   Selection `json:"current"`
}

type Model struct {
	ContextWindow   int64             `json:"contextWindow"`
	MaxOutputTokens int64             `json:"maxOutputTokens"`
	InputModalities []string          `json:"inputModalities"`
	ReasoningLabels map[string]string `json:"reasoningLabels,omitempty"`
	Provider        string            `json:"provider"`
	ProviderLabel   string            `json:"providerLabel"`
	ID              string            `json:"id"`
	Label           string            `json:"label"`
	Description     string            `json:"description"`
	Efforts         []string          `json:"efforts"`
	Default         string            `json:"default"`
	DefaultPlan     string            `json:"defaultPlan"`
	Images          bool              `json:"images"`
}

type Options struct {
	Theme         string                       `json:"theme,omitempty"`
	Resources     map[string]map[string]string `json:"resources,omitempty"`
	CloudProvider string                       `json:"cloudProvider,omitempty"`
	CloudLoggedIn bool                         `json:"cloudLoggedIn"`
	CloudError    string                       `json:"cloudError,omitempty"`
	CloudWarning  string                       `json:"cloudWarning,omitempty"`
	Models        []Model                      `json:"models"`
	Selection     Selection                    `json:"selection"`
	NeedsSetup    bool                         `json:"needsSetup"`
	ConfigPath    string                       `json:"configPath"`
}

type Setup struct {
	ProviderID      string `json:"providerId"`
	BaseURL         string `json:"baseUrl"`
	WireAPI         string `json:"wireApi"`
	APIKey          string `json:"apiKey"`
	ModelID         string `json:"modelId"`
	ContextWindow   int64  `json:"contextWindow"`
	MaxOutputTokens int64  `json:"maxOutputTokens"`
}

type Session struct {
	ID        string    `json:"id"`
	Root      string    `json:"root"`
	Cwd       string    `json:"cwd"`
	Title     string    `json:"title"`
	Updated   string    `json:"updated"`
	Selection Selection `json:"selection"`
	PlanMode  *bool     `json:"planMode,omitempty"`
}

type SessionPage struct {
	Sessions []Session `json:"sessions"`
	Cursor   string    `json:"cursor"`
}

type Attachment struct {
	Hash        string `json:"hash"`
	Filename    string `json:"filename"`
	MediaType   string `json:"mediaType"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Size        int    `json:"size"`
	Unavailable bool   `json:"unavailable,omitempty"`
}

type AttachmentChunk struct {
	Data      string `json:"data"`
	Next      int    `json:"next"`
	MediaType string `json:"mediaType,omitempty"`
}

type TurnImages struct {
	TurnID      string       `json:"turnId"`
	Attachments []Attachment `json:"attachments"`
}

type Activity struct {
	Group             string `json:"group,omitempty"`
	CallID            string `json:"callId,omitempty"`
	ParentToolCallID  string `json:"parentToolCallId,omitempty"`
	ScriptID          string `json:"scriptId,omitempty"`
	CallCount         int    `json:"callCount,omitempty"`
	StartedAt         int64  `json:"startedAt,omitempty"`
	FinishedAt        int64  `json:"finishedAt,omitempty"`
	DurationMS        int64  `json:"durationMs,omitempty"`
	OutputKnown       bool   `json:"outputKnown,omitempty"`
	OutputBytes       int64  `json:"outputBytes,omitempty"`
	OutputIncomplete  bool   `json:"outputIncomplete,omitempty"`
	OutputSaveError   string `json:"outputSaveError,omitempty"`
	OutputStreamError string `json:"outputStreamError,omitempty"`
	ID                string `json:"id"`
	Name              string `json:"name"`
	Title             string `json:"title"`
	Detail            string `json:"detail"`
	Args              string `json:"args"`
	Output            string `json:"output"`
	Error             string `json:"error"`
	Status            string `json:"status"`
	Omitted           int    `json:"omitted"`
	ExitCode          *int   `json:"exitCode,omitempty"`
}

type Cell struct {
	SubmissionID   string       `json:"submissionId,omitempty"`
	SubmissionMode string       `json:"submissionMode,omitempty"`
	InputTurnID    string       `json:"inputTurnId,omitempty"`
	Kind           string       `json:"kind"`
	Text           string       `json:"text"`
	Attachments    []Attachment `json:"attachments,omitempty"`
	Tool           *Activity    `json:"tool,omitempty"`
}

type Turn struct {
	RuntimeMode    string       `json:"runtimeMode,omitempty"`
	ID             string       `json:"id"`
	Prompt         string       `json:"prompt"`
	Attachments    []Attachment `json:"attachments,omitempty"`
	Cells          []Cell       `json:"cells"`
	Planning       bool         `json:"planning"`
	Status         string       `json:"status"`
	DurationMS     *int64       `json:"durationMs,omitempty"`
	PlanDurationMS *int64       `json:"planDurationMs,omitempty"`
}

type CommandOutput struct {
	Offset     int    `json:"offset"`
	NextOffset int    `json:"nextOffset"`
	Bytes      int    `json:"bytes"`
	Text       string `json:"text"`
	Running    bool   `json:"running"`
	Incomplete bool   `json:"incomplete"`
}

type QueuedInput struct {
	ID          string       `json:"id"`
	Sequence    uint64       `json:"sequence"`
	Mode        string       `json:"mode"`
	Text        string       `json:"text"`
	QuestionID  string       `json:"questionId,omitempty"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

type InputQueue struct {
	Version   uint64        `json:"version"`
	Pending   []QueuedInput `json:"pending,omitempty"`
	Returned  []QueuedInput `json:"returned,omitempty"`
	Withdrawn *QueuedInput  `json:"withdrawn,omitempty"`
}

type History struct {
	Queue          *InputQueue     `json:"queue,omitempty"`
	ExpandSteps    *bool           `json:"expandSteps,omitempty"`
	Pending        *PendingSummary `json:"pending,omitempty"`
	AttachmentRead bool            `json:"attachmentRead,omitempty"`
	ActiveImages   *TurnImages     `json:"activeImages,omitempty"`
	Activity       []Cell          `json:"activity,omitempty"`
	Session        Session         `json:"session"`
	Turns          []Turn          `json:"turns"`
	ModelChanges   []ModelChange   `json:"modelChanges,omitempty"`
	Before         int             `json:"before"`
	Plan           *PlanWorkflow   `json:"plan,omitempty"`
	PendingPlan    *PlanWorkflow   `json:"pendingPlan,omitempty"`
}

type PlanWorkflow struct {
	ID             string `json:"id"`
	ProposalTurnID string `json:"proposalTurnId,omitempty"`
	Status         string `json:"status"`
	Objective      string `json:"objective,omitempty"`
	Summary        string `json:"summary,omitempty"`
	DurationMS     *int64 `json:"durationMs,omitempty"`
}

type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

type Question struct {
	ItemID      string           `json:"questionItemId"`
	Recommended string           `json:"recommended,omitempty"`
	ID          string           `json:"id"`
	Header      string           `json:"header"`
	Text        string           `json:"text"`
	Options     []QuestionOption `json:"options"`
}

type QuestionSubmission struct {
	ID      string            `json:"id"`
	Answers map[string]string `json:"answers"`
}

type QuestionSet struct {
	ID    string     `json:"id"`
	Sync  bool       `json:"sync"`
	Items []Question `json:"items"`
}

type DiffPage struct {
	Text string `json:"text"`
	Next int    `json:"next"`
}

// Request contains the parameters shared by the Clara ACP extension methods.
type Request struct {
	SubmissionID string              `json:"submissionId,omitempty"`
	QueueVersion uint64              `json:"queueVersion,omitempty"`
	FollowUp     bool                `json:"followUp,omitempty"`
	CallID       string              `json:"callId,omitempty"`
	Terminal     json.RawMessage     `json:"terminal,omitempty"`
	Actor        string              `json:"actor,omitempty"`
	Question     *QuestionSubmission `json:"question,omitempty"`
	TaskID       string              `json:"taskId,omitempty"`
	TaskBefore   int64               `json:"taskBefore,omitempty"`
	TaskAfter    int64               `json:"taskAfter,omitempty"`
	Search       SearchQuery         `json:"search,omitzero"`
	Message      MessageQuery        `json:"message,omitzero"`
	Cwd          string              `json:"cwd,omitempty"`
	SessionID    string              `json:"sessionId,omitempty"`
	RunID        string              `json:"runId,omitempty"`
	PlanMode     *bool               `json:"planMode,omitempty"`
	Before       int                 `json:"before,omitempty"`
	Text         string              `json:"text,omitempty"`
	Kind         string              `json:"kind,omitempty"`
	Path         string              `json:"path,omitempty"`
	Offset       int                 `json:"offset,omitempty"`
	Setup        Setup               `json:"setup,omitzero"`
	Attachments  []Attachment        `json:"attachments,omitempty"`
}
