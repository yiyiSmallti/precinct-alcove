package projectsecrets

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	awsTimeout = 20 * time.Second
	opTimeout  = 45 * time.Second
)

// CommandResult is what a CLI runner saw.
type CommandResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
}

// Runner runs an external CLI without a shell. exit errors are represented
// by CommandResult.ExitCode; err is for start failures such as a missing
// executable.
type Runner func(ctx context.Context, program string, args []string, stdin []byte) (CommandResult, error)

// ExecRunner runs the command directly.
func ExecRunner() Runner {
	return func(ctx context.Context, program string, args []string, stdin []byte) (CommandResult, error) {
		cmd := exec.CommandContext(ctx, program, args...)
		if stdin != nil {
			cmd.Stdin = bytes.NewReader(stdin)
		}
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		err := cmd.Run()
		res := CommandResult{Stdout: out.Bytes(), Stderr: errb.Bytes()}
		if err == nil {
			return res, nil
		}
		if ee, ok := err.(*exec.ExitError); ok {
			res.ExitCode = ee.ExitCode()
			return res, nil
		}
		return res, err
	}
}

type awsQuery struct {
	name   string
	entry  Entry
	key    string
	cached string
}

type awsRawResult struct {
	value string
	err   error
}

func awsKey(e Entry) string {
	return e.SecretID + "\x00" + e.Region + "\x00" + e.Profile
}

func fetchAWSSecret(ctx context.Context, run Runner, e Entry) (string, error) {
	args := []string{
		"secretsmanager", "get-secret-value",
		"--secret-id=" + e.SecretID,
		"--query", "SecretString",
		"--output", "text",
	}
	if e.Region != "" {
		args = append(args, "--region="+e.Region)
	}
	if e.Profile != "" {
		args = append(args, "--profile="+e.Profile)
	}
	cctx, cancel := context.WithTimeout(ctx, awsTimeout)
	defer cancel()
	res, err := run(cctx, "aws", args, nil)
	if err != nil {
		if cctx.Err() != nil {
			return "", fmt.Errorf("AWS CLI 超时")
		}
		return "", fmt.Errorf("AWS CLI 执行失败：%v", err)
	}
	if res.ExitCode != 0 {
		detail := cleanCLIDetail(res.Stderr)
		if detail == "" {
			detail = fmt.Sprintf("退出码 %d", res.ExitCode)
		}
		return "", fmt.Errorf("AWS Secrets Manager 读取失败：%s", detail)
	}
	out := string(res.Stdout)
	if strings.HasSuffix(out, "\r\n") {
		out = out[:len(out)-2]
	} else if strings.HasSuffix(out, "\n") {
		out = out[:len(out)-1]
	}
	return out, nil
}

func resolveAWSBatch(ctx context.Context, run Runner, queries []awsQuery) map[string]awsRawResult {
	out := make(map[string]awsRawResult, len(queries))
	raw := map[string]*awsRawResult{}
	for _, q := range queries {
		key := awsKey(q.entry)
		r, ok := raw[key]
		if !ok {
			val, err := fetchAWSSecret(ctx, run, q.entry)
			r = &awsRawResult{value: val, err: err}
			raw[key] = r
		}
		if r.err != nil {
			out[q.name] = awsRawResult{err: r.err}
			continue
		}
		value := r.value
		if q.entry.JSONKey != "" {
			extracted, err := extractJSONKey(r.value, q.entry.SecretID, q.entry.JSONKey)
			if err != nil {
				out[q.name] = awsRawResult{err: err}
				continue
			}
			value = extracted
		}
		out[q.name] = awsRawResult{value: value}
	}
	return out
}

func extractJSONKey(raw, secretID, key string) (string, error) {
	var parsed any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&parsed); err != nil {
		return "", fmt.Errorf("AWS 密钥 %s 不是有效 JSON，无法读取字段 %s", secretID, key)
	}
	obj, ok := parsed.(map[string]any)
	if !ok {
		return "", fmt.Errorf("AWS 密钥 %s 的 JSON 根不是对象", secretID)
	}
	v, ok := obj[key]
	if !ok || v == nil {
		return "", fmt.Errorf("AWS 密钥 %s 缺少字段 %s", secretID, key)
	}
	switch val := v.(type) {
	case string:
		return val, nil
	case json.Number:
		return val.String(), nil
	case bool:
		if val {
			return "true", nil
		}
		return "false", nil
	default:
		b, err := json.Marshal(val)
		if err != nil {
			return "", fmt.Errorf("AWS 密钥 %s 的字段 %s 无法转换为文本", secretID, key)
		}
		return string(b), nil
	}
}

func cleanCLIDetail(b []byte) string {
	s := strings.TrimSpace(string(b))
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return s
}

func opRefQueries(entries []Entry) []Entry {
	out := make([]Entry, 0, len(entries))
	for _, e := range entries {
		if e.Provider == ProviderOnePassword {
			out = append(out, e)
		}
	}
	return out
}

func resolveOnePasswordBatch(ctx context.Context, run Runner, entries []Entry) map[string]awsRawResult {
	out := map[string]awsRawResult{}
	groups := map[string][]Entry{}
	for _, e := range entries {
		if !isSafeOPReference(e.Reference) {
			out[e.Name] = awsRawResult{err: fmt.Errorf("1Password 引用无效：必须以 op:// 开头，且不能包含模板字符或控制字符")}
			continue
		}
		if e.Account != "" && !isSafeAccount(e.Account) {
			out[e.Name] = awsRawResult{err: fmt.Errorf("1Password 账号标识无效")}
			continue
		}
		groups[e.Account] = append(groups[e.Account], e)
	}
	for account, group := range groups {
		if len(group) > 1 {
			if vals, err := runOPInject(ctx, run, account, group); err == nil {
				for name, val := range vals {
					out[name] = awsRawResult{value: val}
				}
				continue
			}
			// Fall through to single reads for exact per-entry errors.
		}
		for _, e := range group {
			val, err := runOPSingle(ctx, run, e)
			out[e.Name] = awsRawResult{value: val, err: err}
		}
	}
	return out
}

func opDelimiter() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return "__ALCOVE_OP_SEP_" + hex.EncodeToString(b[:]) + "__"
}

func runOPInject(ctx context.Context, run Runner, account string, group []Entry) (map[string]string, error) {
	delim := opDelimiter()
	var b strings.Builder
	for _, e := range group {
		b.WriteString("{{ ")
		b.WriteString(e.Reference)
		b.WriteString(" }}")
		b.WriteString(delim)
	}
	tmp, err := os.CreateTemp("", "alcove-op-inject-*.tpl")
	if err != nil {
		return nil, err
	}
	path := tmp.Name()
	defer os.Remove(path)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return nil, err
	}
	if _, err := tmp.WriteString(b.String()); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	args := []string{"--cache=false", "inject", "-i", path}
	if account != "" {
		args = append(args, "--account="+account)
	}
	cctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	res, err := run(cctx, "op", args, nil)
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("1Password inject 失败：%s", cleanCLIDetail(res.Stderr))
	}
	parts := strings.Split(string(res.Stdout), delim)
	if len(parts) < 2 {
		return nil, fmt.Errorf("1Password 返回数量不匹配")
	}
	trailing := parts[len(parts)-1]
	parts = parts[:len(parts)-1]
	if len(parts) != len(group) || strings.TrimSpace(trailing) != "" {
		return nil, fmt.Errorf("1Password 返回数量不匹配")
	}
	out := make(map[string]string, len(group))
	for i, e := range group {
		out[e.Name] = parts[i]
	}
	return out, nil
}

func runOPSingle(ctx context.Context, run Runner, e Entry) (string, error) {
	args := []string{"--cache=false", "read", "--no-newline", e.Reference}
	if e.Account != "" {
		args = append(args, "--account="+e.Account)
	}
	cctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	res, err := run(cctx, "op", args, nil)
	if err != nil {
		if cctx.Err() != nil {
			return "", fmt.Errorf("1Password CLI 超时")
		}
		return "", fmt.Errorf("1Password CLI 执行失败：%v", err)
	}
	if res.ExitCode != 0 {
		detail := cleanCLIDetail(res.Stderr)
		if detail == "" {
			detail = fmt.Sprintf("退出码 %d", res.ExitCode)
		}
		return "", fmt.Errorf("1Password 读取失败：%s", detail)
	}
	return string(res.Stdout), nil
}
