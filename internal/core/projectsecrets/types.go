// Package projectsecrets stores per-workspace environment secrets and
// resolves them for task and terminal launches. Literal values live only in
// the system credential store; the project file holds non-sensitive binding
// metadata (variable names, references, provider settings).
package projectsecrets

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Providers a project secret can be bound to.
const (
	ProviderVault       = "host-vault"
	ProviderOnePassword = "onepassword"
	ProviderAWS         = "aws-secrets-manager"
	ProviderHostEnv     = "host-env"
)

// Stages when a secret is injected.
const (
	StageRuntime = "runtime"
	StageBuild   = "build"
	StageBoth    = "both"
	StageAll     = "all"
)

// Entry is one project secret declaration and its non-sensitive binding.
// A literal value for ProviderVault is never stored here.
type Entry struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required"`
	Stage       string `json:"stage,omitempty"`
	Provider    string `json:"provider"`
	// 1Password binding.
	Reference string `json:"reference,omitempty"`
	Account   string `json:"account,omitempty"`
	// AWS Secrets Manager binding.
	SecretID string `json:"secretId,omitempty"`
	JSONKey  string `json:"jsonKey,omitempty"`
	Region   string `json:"region,omitempty"`
	Profile  string `json:"profile,omitempty"`
	// Host environment binding.
	EnvVarName string `json:"envVarName,omitempty"`

	// HasValue reports whether a literal secret exists in the credential
	// store. It is derived and never persisted.
	HasValue bool `json:"-"`
}

// UnmarshalJSON gives required its documented default of true when absent.
func (e *Entry) UnmarshalJSON(data []byte) error {
	type plain Entry
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if _, ok := fields["required"]; !ok {
		p.Required = true
	}
	*e = Entry(p)
	return nil
}

// StageOf is the effective injection stage.
func (e Entry) StageOf() string {
	if e.Stage == "" {
		return StageRuntime
	}
	return e.Stage
}

// Ref is the non-sensitive reference shown in the interface.
func (e Entry) Ref() string {
	switch e.Provider {
	case ProviderVault:
		if e.HasValue {
			return "本机钥匙串"
		}
		return "本机钥匙串（未填写值）"
	case ProviderOnePassword:
		return e.Reference
	case ProviderAWS:
		ref := e.SecretID
		if e.JSONKey != "" {
			ref += "#" + e.JSONKey
		}
		if e.Region != "" {
			ref += " · " + e.Region
		}
		return ref
	case ProviderHostEnv:
		return "$" + e.EnvVarName
	}
	return e.Provider
}

var (
	envNameRe     = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,127}$`)
	accountRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@+/-]{0,127}$`)
	awsArgRe      = regexp.MustCompile(`^[A-Za-z0-9/_+=.@-]+$`)
	awsSecretIDRe = regexp.MustCompile(`^[A-Za-z0-9:/_+=.@-]+$`)
)

// reservedExact are names a project secret may not set.
var reservedExact = map[string]bool{
	"PATH": true, "HOME": true, "USER": true, "SHELL": true, "TERM": true,
	"PWD": true, "OLDPWD": true, "TMPDIR": true, "NODE_OPTIONS": true,
	"NODE_PATH": true, "IFS": true, "ENV": true, "BASH_ENV": true,
	"PROMPT_COMMAND": true, "ZDOTDIR": true, "GIT_SSH_COMMAND": true,
	"GIT_ASKPASS": true, "SSH_ASKPASS": true, "PYTHONPATH": true,
	"RUBYOPT": true, "PERL5OPT": true, "HTTP_PROXY": true,
	"HTTPS_PROXY": true, "ALL_PROXY": true, "NO_PROXY": true,
	"ANTHROPIC_BASE_URL": true, "OPENAI_BASE_URL": true,
}

var reservedPrefixes = []string{"ALCOVE_", "ORCA_", "LD_", "DYLD_", "ELECTRON_", "NPM_CONFIG_"}

// ValidateName normalizes and checks an environment variable name.
func ValidateName(name string) (string, error) {
	n := strings.ToUpper(strings.TrimSpace(name))
	if n == "" {
		return "", fmt.Errorf("密钥名不能为空")
	}
	if !envNameRe.MatchString(n) {
		return "", fmt.Errorf("密钥名只能使用大写字母、数字和下划线，且不能以数字开头")
	}
	if reservedExact[n] {
		return "", fmt.Errorf("%s 是保留的环境变量，不能作为项目密钥", n)
	}
	for _, p := range reservedPrefixes {
		if strings.HasPrefix(n, p) {
			return "", fmt.Errorf("%s 前缀的环境变量保留给 Alcove 或运行环境", p)
		}
	}
	return n, nil
}

func isSafeOPReference(ref string) bool {
	if !strings.HasPrefix(ref, "op://") || len(ref) > 512 {
		return false
	}
	if strings.Contains(ref, "{{") || strings.Contains(ref, "}}") || strings.ContainsRune(ref, '`') {
		return false
	}
	for _, r := range ref {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func isSafeAccount(account string) bool {
	return account != "" && !strings.HasPrefix(account, "-") && accountRe.MatchString(account)
}

func isSafeAWSArg(v string) bool {
	return v != "" && !strings.HasPrefix(v, "-") && awsArgRe.MatchString(v)
}

func isSafeAWSSecretID(v string) bool {
	return v != "" && !strings.HasPrefix(v, "-") && awsSecretIDRe.MatchString(v)
}

// Normalize validates an entry and trims its fields.
func Normalize(e Entry) (Entry, error) {
	name, err := ValidateName(e.Name)
	if err != nil {
		return e, err
	}
	e.Name = name
	e.Description = strings.TrimSpace(e.Description)
	e.Stage = strings.TrimSpace(e.Stage)
	switch e.Stage {
	case "", StageRuntime, StageBuild, StageBoth:
	default:
		return e, fmt.Errorf("阶段只能是 runtime、build 或 both")
	}
	e.Provider = strings.TrimSpace(e.Provider)
	if e.Provider == "" {
		e.Provider = ProviderVault
	}
	switch e.Provider {
	case ProviderVault:
		e.Reference, e.Account, e.SecretID, e.JSONKey, e.Region, e.Profile, e.EnvVarName = "", "", "", "", "", "", ""
	case ProviderOnePassword:
		e.Reference = strings.TrimSpace(e.Reference)
		e.Account = strings.TrimSpace(e.Account)
		if !isSafeOPReference(e.Reference) {
			return e, fmt.Errorf("1Password 引用必须以 op:// 开头，且不能包含模板字符或控制字符")
		}
		if e.Account != "" && !isSafeAccount(e.Account) {
			return e, fmt.Errorf("1Password 账号格式不正确")
		}
		e.SecretID, e.JSONKey, e.Region, e.Profile, e.EnvVarName = "", "", "", "", ""
	case ProviderAWS:
		e.SecretID = strings.TrimSpace(e.SecretID)
		e.JSONKey = strings.TrimSpace(e.JSONKey)
		e.Region = strings.TrimSpace(e.Region)
		e.Profile = strings.TrimSpace(e.Profile)
		if !isSafeAWSSecretID(e.SecretID) {
			return e, fmt.Errorf("AWS Secret ID 不能为空，且不能以 - 开头或包含不支持的字符")
		}
		if e.JSONKey != "" && (strings.HasPrefix(e.JSONKey, "-") || strings.ContainsAny(e.JSONKey, "\r\n\x00")) {
			return e, fmt.Errorf("AWS JSON 字段名格式不正确")
		}
		if e.Region != "" && !isSafeAWSArg(e.Region) {
			return e, fmt.Errorf("AWS 区域格式不正确")
		}
		if e.Profile != "" && !isSafeAWSArg(e.Profile) {
			return e, fmt.Errorf("AWS profile 格式不正确")
		}
		e.Reference, e.Account, e.EnvVarName = "", "", ""
	case ProviderHostEnv:
		src, err := ValidateHostEnvName(e.EnvVarName)
		if err != nil {
			return e, fmt.Errorf("宿主环境变量名不正确：%w", err)
		}
		e.EnvVarName = src
		e.Reference, e.Account, e.SecretID, e.JSONKey, e.Region, e.Profile = "", "", "", "", "", ""
	default:
		return e, fmt.Errorf("不支持的密钥来源 %q", e.Provider)
	}
	return e, nil
}

// ValidateHostEnvName checks a host environment variable used as a source.
func ValidateHostEnvName(name string) (string, error) {
	n := strings.ToUpper(strings.TrimSpace(name))
	if n == "" || !envNameRe.MatchString(n) {
		return "", fmt.Errorf("只能使用大写字母、数字和下划线，且不能以数字开头")
	}
	return n, nil
}

// ActiveFor is ActiveAt with the explicit stage semantics.
func (e Entry) ActiveFor(stage string) bool {
	if stage == "" {
		stage = StageRuntime
	}
	if stage == StageAll {
		return true
	}
	s := e.Stage
	if s == "" || s == StageRuntime {
		return stage == StageRuntime
	}
	if s == StageBuild {
		return stage == StageBuild
	}
	if s == StageBoth {
		return stage == StageRuntime || stage == StageBuild
	}
	return false
}
