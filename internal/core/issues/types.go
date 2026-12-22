// Package issues implements unified Issue tracking and GitHub Projects v2
// clients across GitHub, GitLab, Linear, Jira, and Gitea, together with source
// configuration persistence backed by Alcove's credential secret store.
package issues

import (
	"context"
	"strings"
	"time"
)

// Provider identifies an issue tracker backend.
type Provider string

const (
	ProviderGitHub Provider = "github"
	ProviderGitLab Provider = "gitlab"
	ProviderLinear Provider = "linear"
	ProviderJira   Provider = "jira"
	ProviderGitea  Provider = "gitea"
)

// AuthMode selects how a source authenticates to its backend.
type AuthMode string

const (
	AuthToken AuthMode = "token"
	AuthCLI   AuthMode = "cli"
)

// ProviderInfo describes static UI and protocol metadata for a provider.
type ProviderInfo struct {
	ID               Provider
	Name             string
	DefaultBaseURL   string
	SupportsCLI      bool
	CLIName          string
	SupportsProjects bool
	NeedsEmail       bool
	SupportsServer   bool
	TargetLabel      string
	TargetHint       string
	SearchHint       string
}

// Providers lists every supported provider in display order.
var Providers = []ProviderInfo{
	{
		ID:               ProviderGitHub,
		Name:             "GitHub",
		DefaultBaseURL:   "https://api.github.com",
		SupportsCLI:      true,
		CLIName:          "gh",
		SupportsProjects: true,
		TargetLabel:      "仓库",
		TargetHint:       "owner/repo（留空可搜索全账号 Issue）",
		SearchHint:       "搜索标题、#编号或 GitHub 语法…",
	},
	{
		ID:             ProviderGitLab,
		Name:           "GitLab",
		DefaultBaseURL: "https://gitlab.com",
		SupportsCLI:    true,
		CLIName:        "glab",
		TargetLabel:    "项目路径",
		TargetHint:     "group/project（留空可列出有权限的 Issue）",
		SearchHint:     "搜索标题或 #编号…",
	},
	{
		ID:             ProviderLinear,
		Name:           "Linear",
		DefaultBaseURL: "https://api.linear.app/graphql",
		TargetLabel:    "团队标识",
		TargetHint:     "例如 ENG（留空列出全部团队）",
		SearchHint:     "搜索标题或编号…",
	},
	{
		ID:             ProviderJira,
		Name:           "Jira",
		DefaultBaseURL: "https://your-site.atlassian.net",
		NeedsEmail:     true,
		SupportsServer: true,
		TargetLabel:    "项目 Key",
		TargetHint:     "例如 PROJ（留空按全部可见项目查询）",
		SearchHint:     "关键词或 JQL（例如 project = PROJ AND status != Done）…",
	},
	{
		ID:             ProviderGitea,
		Name:           "Gitea",
		DefaultBaseURL: "https://gitea.com",
		TargetLabel:    "仓库",
		TargetHint:     "owner/repo（留空搜索跨仓库 Issue）",
		SearchHint:     "搜索关键词或 #编号…",
	},
}

// ProviderMeta returns static info for provider p.
func ProviderMeta(p Provider) (ProviderInfo, bool) {
	for _, info := range Providers {
		if info.ID == p {
			return info, true
		}
	}
	return ProviderInfo{}, false
}

// ProviderLabel returns the user-facing display name of provider p.
func ProviderLabel(p Provider) string {
	if info, ok := ProviderMeta(p); ok {
		return info.Name
	}
	return string(p)
}

// SourceConfig is the persisted non-secret configuration for one issue source.
// Tokens are never serialized here; they live exclusively in SecretStore.
type SourceConfig struct {
	ID         string    `json:"id"`
	Provider   Provider  `json:"provider"`
	Label      string    `json:"label"`
	BaseURL    string    `json:"baseUrl,omitempty"`
	AuthMode   AuthMode  `json:"authMode,omitempty"` // "token" (default) or "cli"
	Email      string    `json:"email,omitempty"`    // Jira Cloud email for Basic auth
	JiraServer bool      `json:"jiraServer,omitempty"`
	Target     string    `json:"target,omitempty"` // owner/repo, group/project, team key, or Jira project key
	CreatedAt  time.Time `json:"createdAt"`
}

// EffectiveBaseURL returns BaseURL trimmed or the provider default.
func (s SourceConfig) EffectiveBaseURL() string {
	b := strings.TrimRight(strings.TrimSpace(s.BaseURL), "/")
	if b != "" {
		return b
	}
	if info, ok := ProviderMeta(s.Provider); ok {
		return info.DefaultBaseURL
	}
	return ""
}

// EffectiveAuthMode returns AuthCLI when explicitly configured for a CLI-capable provider, else AuthToken.
func (s SourceConfig) EffectiveAuthMode() AuthMode {
	if s.AuthMode == AuthCLI {
		if info, ok := ProviderMeta(s.Provider); ok && info.SupportsCLI {
			return AuthCLI
		}
	}
	return AuthToken
}

// DisplayName returns the source's label, or a fallback combining provider and target.
func (s SourceConfig) DisplayName() string {
	if strings.TrimSpace(s.Label) != "" {
		return strings.TrimSpace(s.Label)
	}
	name := ProviderLabel(s.Provider)
	if strings.TrimSpace(s.Target) != "" {
		return name + " · " + strings.TrimSpace(s.Target)
	}
	return name
}

// Credentials carries runtime authentication secrets resolved for a client call.
type Credentials struct {
	Token   string
	Email   string
	UseCLI  bool
	CLIPath string
	WorkDir string // optional git repo dir for git credential fallback
}

// User represents an author or assignee on any tracker.
type User struct {
	ID       string `json:"id,omitempty"`
	Login    string `json:"login,omitempty"`
	Name     string `json:"name,omitempty"`
	Email    string `json:"email,omitempty"`
	Avatar   string `json:"avatar,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

// Display returns the best human-readable name for a user.
func (u User) Display() string {
	if strings.TrimSpace(u.Name) != "" {
		return strings.TrimSpace(u.Name)
	}
	if strings.TrimSpace(u.Login) != "" {
		return strings.TrimSpace(u.Login)
	}
	if strings.TrimSpace(u.Email) != "" {
		return strings.TrimSpace(u.Email)
	}
	return u.ID
}

// Handle returns the identifier used in API mutations for this user.
func (u User) Handle() string {
	if strings.TrimSpace(u.Login) != "" {
		return strings.TrimSpace(u.Login)
	}
	if strings.TrimSpace(u.ID) != "" {
		return strings.TrimSpace(u.ID)
	}
	return strings.TrimSpace(u.Name)
}

// Label is an issue tag/label.
type Label struct {
	ID    string `json:"id,omitempty"`
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
}

// Comment is a single comment on an issue.
type Comment struct {
	ID        string    `json:"id"`
	Author    User      `json:"author"`
	Body      string    `json:"body"`
	URL       string    `json:"url,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt,omitempty"`
}

// StateOption is an available workflow state or transition target.
type StateOption struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Category string `json:"category,omitempty"` // "open", "in_progress", "closed"
	Color    string `json:"color,omitempty"`
}

// TeamOrProject is a selectable scope (Linear team, Jira project, etc.).
type TeamOrProject struct {
	ID   string `json:"id"`
	Key  string `json:"key"`
	Name string `json:"name"`
}

// IssueTypeOption is a selectable issue type (primarily Jira).
type IssueTypeOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Metadata holds filter and editor options for a source/target.
type Metadata struct {
	Note       string            `json:"note,omitempty"` // what could not be read; "" when all was
	States     []StateOption     `json:"states,omitempty"`
	Assignees  []User            `json:"assignees,omitempty"`
	Labels     []Label           `json:"labels,omitempty"`
	Scopes     []TeamOrProject   `json:"scopes,omitempty"`
	IssueTypes []IssueTypeOption `json:"issueTypes,omitempty"`
}

// Issue is the unified model across all five issue trackers.
type Issue struct {
	ID            string        `json:"id"`
	Key           string        `json:"key"` // e.g. "#42", "ENG-12", "PROJ-9"
	Number        int           `json:"number,omitempty"`
	Provider      Provider      `json:"provider"`
	SourceID      string        `json:"sourceId,omitempty"`
	Repo          string        `json:"repo,omitempty"` // owner/repo, group/project, team key, project key
	TeamID        string        `json:"teamId,omitempty"`
	Title         string        `json:"title"`
	Body          string        `json:"body,omitempty"`
	State         string        `json:"state"`                   // provider label e.g. open, closed, In Progress
	StateID       string        `json:"stateId,omitempty"`       // provider workflow state ID
	StateCategory string        `json:"stateCategory,omitempty"` // "open", "in_progress", "closed"
	Priority      string        `json:"priority,omitempty"`
	URL           string        `json:"url,omitempty"`
	Author        User          `json:"author,omitempty"`
	Assignees     []User        `json:"assignees,omitempty"`
	Labels        []Label       `json:"labels,omitempty"`
	CommentsCount int           `json:"commentsCount,omitempty"`
	CreatedAt     time.Time     `json:"createdAt"`
	UpdatedAt     time.Time     `json:"updatedAt"`
	Comments      []Comment     `json:"comments,omitempty"`
	CommentsNote  string        `json:"commentsNote,omitempty"` // why Comments is not all of them; "" when it is
	Transitions   []StateOption `json:"transitions,omitempty"`
}

// IsClosed reports whether the issue is in a closed/done/canceled state.
func (i Issue) IsClosed() bool {
	if i.StateCategory == "closed" {
		return true
	}
	low := strings.ToLower(strings.TrimSpace(i.State))
	return low == "closed" || low == "done" || low == "canceled" || low == "cancelled" || low == "completed"
}

// StateLabel is the state as the window shows it. GitHub, GitLab and Gitea
// have two, which are said in Chinese; Linear's and Jira's carry the names the
// team gave them.
func (i Issue) StateLabel() string {
	switch i.Provider {
	case ProviderGitHub, ProviderGitLab, ProviderGitea:
		if i.IsClosed() {
			return "已关闭"
		}
		return "进行中"
	}
	return i.State
}

// ListFilter configures listing and searching issues.
type ListFilter struct {
	Target   string // optional override for SourceConfig.Target
	State    string // "open", "closed", "all"
	Assignee string // "", "@me", or username/id
	Label    string // optional label name
	Query    string // search text or JQL
	Page     int    // 1-based page number
	PerPage  int    // items per page (default 25)
	Cursor   string // ListResult.NextCursor of the page before
}

// Normalized returns a copy of f with sane defaults.
func (f ListFilter) Normalized() ListFilter {
	if f.State == "" {
		f.State = "open"
	}
	if f.Page < 1 {
		f.Page = 1
	}
	if f.PerPage <= 0 {
		f.PerPage = 25
	}
	if f.PerPage > 100 {
		f.PerPage = 100
	}
	f.Target = strings.TrimSpace(f.Target)
	f.Assignee = strings.TrimSpace(f.Assignee)
	f.Label = strings.TrimSpace(f.Label)
	f.Query = strings.TrimSpace(f.Query)
	return f
}

// ListResult is a single page of issues.
type ListResult struct {
	Items      []Issue `json:"items"`
	Page       int     `json:"page"`
	TotalPages int     `json:"totalPages"` // 0 when the service does not say
	HasMore    bool    `json:"hasMore"`
	NextCursor string  `json:"nextCursor,omitempty"`
}

// CreateInput holds parameters for creating a new issue.
type CreateInput struct {
	Target    string   `json:"target,omitempty"`
	Title     string   `json:"title"`
	Body      string   `json:"body,omitempty"`
	IssueType string   `json:"issueType,omitempty"`
	StateID   string   `json:"stateId,omitempty"`
	Assignees []string `json:"assignees,omitempty"`
	Labels    []string `json:"labels,omitempty"`
}

// UpdateInput holds incremental or replacement updates for an issue.
type UpdateInput struct {
	Title           *string   `json:"title,omitempty"`
	Body            *string   `json:"body,omitempty"`
	State           *string   `json:"state,omitempty"`        // "open" / "closed" for GitHub/GitLab/Gitea
	StateID         *string   `json:"stateId,omitempty"`      // Linear stateId
	TransitionID    *string   `json:"transitionId,omitempty"` // Jira transitionId
	Assignees       *[]string `json:"assignees,omitempty"`
	AddAssignees    []string  `json:"addAssignees,omitempty"`
	RemoveAssignees []string  `json:"removeAssignees,omitempty"`
	Labels          *[]string `json:"labels,omitempty"`
	AddLabels       []string  `json:"addLabels,omitempty"`
	RemoveLabels    []string  `json:"removeLabels,omitempty"`
}

// Client is implemented by each issue tracker backend.
type Client interface {
	ListIssues(ctx context.Context, filter ListFilter) (ListResult, error)
	GetIssue(ctx context.Context, target, key string) (*Issue, error)
	CreateIssue(ctx context.Context, in CreateInput) (*Issue, error)
	UpdateIssue(ctx context.Context, target, key string, in UpdateInput) (*Issue, error)
	AddComment(ctx context.Context, target, key, body string) (*Comment, error)
	ListMetadata(ctx context.Context, target string) (Metadata, error)
}

// GitHubProjectsClient is an optional capability implemented by the GitHub client.
type GitHubProjectsClient interface {
	ListProjects(ctx context.Context, owner, repo string) ([]ProjectSummary, error)
	ResolveProject(ctx context.Context, ref string) (project ProjectSummary, viewNumber int, err error)
	GetProjectTable(ctx context.Context, projectID string, viewNumber int) (*ProjectTable, error)
	UpdateProjectItemField(ctx context.Context, projectID, itemID, fieldID string, value *ProjectFieldMutation) error
}

// ProjectSummary describes a discoverable GitHub Project v2.
type ProjectSummary struct {
	ID         string `json:"id"`
	Number     int    `json:"number"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	Owner      string `json:"owner"`
	Closed     bool   `json:"closed,omitempty"`
	ItemsCount int    `json:"itemsCount,omitempty"`
}

// ProjectViewLayout matches GitHub Projects v2 layout constants.
type ProjectViewLayout string

const (
	LayoutTable   ProjectViewLayout = "TABLE_LAYOUT"
	LayoutBoard   ProjectViewLayout = "BOARD_LAYOUT"
	LayoutRoadmap ProjectViewLayout = "ROADMAP_LAYOUT"
)

// ProjectView describes one saved view of a GitHub Project v2.
type ProjectView struct {
	ID            string            `json:"id"`
	Number        int               `json:"number"`
	Name          string            `json:"name"`
	Layout        ProjectViewLayout `json:"layout"`
	Filter        string            `json:"filter,omitempty"`
	GroupByField  string            `json:"groupByField,omitempty"` // field ID
	VisibleFields []string          `json:"visibleFields,omitempty"`
	SortBy        []ProjectSort     `json:"sortBy,omitempty"`
}

// ProjectSort is one field a view sorts its items by.
type ProjectSort struct {
	FieldID string `json:"fieldId"`
	Desc    bool   `json:"desc,omitempty"`
}

// ProjectFieldOption is one option of a ProjectV2SingleSelectField.
type ProjectFieldOption struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
}

// ProjectIteration is one iteration of a ProjectV2IterationField.
type ProjectIteration struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	StartDate string `json:"startDate,omitempty"`
	Duration  int    `json:"duration,omitempty"`
}

// ProjectField describes a column/field on a GitHub Project v2.
type ProjectField struct {
	ID         string               `json:"id"`
	Name       string               `json:"name"`
	DataType   string               `json:"dataType"` // TITLE, ASSIGNEES, LABELS, SINGLE_SELECT, ITERATION, TEXT, NUMBER, DATE, REPOSITORY, ...
	Options    []ProjectFieldOption `json:"options,omitempty"`
	Iterations []ProjectIteration   `json:"iterations,omitempty"`
}

// ProjectFieldValue is one cell's value in a GitHub Project v2 item.
type ProjectFieldValue struct {
	FieldID     string   `json:"fieldId"`
	FieldName   string   `json:"fieldName"`
	Kind        string   `json:"kind"` // "single-select", "iteration", "text", "number", "date", "labels", "users"
	Text        string   `json:"text,omitempty"`
	OptionID    string   `json:"optionId,omitempty"`
	OptionName  string   `json:"optionName,omitempty"`
	OptionColor string   `json:"optionColor,omitempty"`
	IterationID string   `json:"iterationId,omitempty"`
	Number      *float64 `json:"number,omitempty"`
	Date        string   `json:"date,omitempty"`
}

// Display returns a compact human-readable representation of a field value.
func (v ProjectFieldValue) Display() string {
	switch v.Kind {
	case "single-select":
		return v.OptionName
	case "iteration":
		return v.Text
	case "date":
		return v.Date
	case "number":
		if v.Number != nil {
			return formatCompactFloat(*v.Number)
		}
		return ""
	default:
		return v.Text
	}
}

// ProjectFieldMutation specifies a new value when editing a GitHub Project v2 cell.
type ProjectFieldMutation struct {
	Kind        string   `json:"kind"` // "single-select", "iteration", "text", "number", "date"
	OptionID    string   `json:"optionId,omitempty"`
	IterationID string   `json:"iterationId,omitempty"`
	Text        string   `json:"text,omitempty"`
	Number      *float64 `json:"number,omitempty"`
	Date        string   `json:"date,omitempty"`
}

// ProjectItem is one row/card in a GitHub Project v2.
type ProjectItem struct {
	ID          string                       `json:"id"`
	ItemType    string                       `json:"itemType"` // "ISSUE", "PULL_REQUEST", "DRAFT_ISSUE", "REDACTED"
	ContentID   string                       `json:"contentId,omitempty"`
	Number      int                          `json:"number,omitempty"`
	Title       string                       `json:"title"`
	Body        string                       `json:"body,omitempty"`
	URL         string                       `json:"url,omitempty"`
	State       string                       `json:"state,omitempty"`
	Repo        string                       `json:"repo,omitempty"`
	Assignees   []User                       `json:"assignees,omitempty"`
	Labels      []Label                      `json:"labels,omitempty"`
	FieldValues map[string]ProjectFieldValue `json:"fieldValues,omitempty"` // keyed by field ID
}

// ProjectTable is the complete loaded state of a GitHub Project v2 view.
type ProjectTable struct {
	Project      ProjectSummary `json:"project"`
	Views        []ProjectView  `json:"views"`
	SelectedView ProjectView    `json:"selectedView"`
	Fields       []ProjectField `json:"fields"`
	Items        []ProjectItem  `json:"items"`
	TotalItems   int            `json:"totalItems"` // how many the view holds; Items may stop short of it
}

// ProjectBoardColumn groups project items by a single-select or iteration column.
type ProjectBoardColumn struct {
	Key       string                `json:"key"`
	Label     string                `json:"label"`
	Color     string                `json:"color,omitempty"`
	FieldID   string                `json:"fieldId"`
	DropValue *ProjectFieldMutation `json:"dropValue,omitempty"` // nil clears the field
	Items     []ProjectItem         `json:"items"`
}

// CLIStatus reports whether a hosted CLI (gh or glab) is available and logged in.
type CLIStatus struct {
	Provider  Provider `json:"provider"`
	Tool      string   `json:"tool"`
	Installed bool     `json:"installed"`
	LoggedIn  bool     `json:"loggedIn"`
	Account   string   `json:"account,omitempty"`
	Host      string   `json:"host,omitempty"`
	Error     string   `json:"error,omitempty"`
}

// DetectedRepo is a git remote discovered from an Alcove workspace.
type DetectedRepo struct {
	WorkspaceID   string   `json:"workspaceId"`
	WorkspaceName string   `json:"workspaceName"`
	Dir           string   `json:"dir"`
	Provider      Provider `json:"provider"`
	Host          string   `json:"host"`
	BaseURL       string   `json:"baseUrl"`
	Target        string   `json:"target"` // owner/repo or group/project
}
