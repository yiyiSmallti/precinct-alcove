package bots

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Channel platform identifiers extracted from external agents.
const (
	ChannelFeishu   = "feishu"
	ChannelWeCom    = "wecom"
	ChannelTelegram = "telegram"
	ChannelSlack    = "slack"
	ChannelDiscord  = "discord"
)

// ImportedChannel is one messaging channel binding extracted from an external
// agent's configuration (OpenClaw or Hermes). Secret fields are NEVER written
// into bot.json, BOT.md, SOUL.md or .alcovebot; they are only staged and saved
// via Alcove's SecretStore (Keychain).
type ImportedChannel struct {
	Platform       string   `json:"platform"`
	Label          string   `json:"label"`
	Native         bool     `json:"native"`
	Enabled        bool     `json:"enabled"`
	AppID          string   `json:"appId,omitempty"`
	Lark           bool     `json:"lark,omitempty"`
	CorpID         string   `json:"corpId,omitempty"`
	AgentID        string   `json:"agentId,omitempty"`
	Owner          string   `json:"owner,omitempty"`
	Allow          []string `json:"allow,omitempty"`
	Token          string   `json:"token,omitempty"`
	Aux            string   `json:"aux,omitempty"`
	CallbackToken  string   `json:"callbackToken,omitempty"`
	EncodingAESKey string   `json:"encodingAesKey,omitempty"`
}

// DisplayLabel returns a non-secret label for UI preview (e.g. "飞书（cli_xxx）").
func (c ImportedChannel) DisplayLabel() string {
	id := firstNonEmptyStr(c.AppID, c.CorpID)
	if id != "" {
		return fmt.Sprintf("%s（%s）", c.Label, id)
	}
	return c.Label
}

// ---- .env reader and ${VAR} resolver

func loadDotEnvFiles(dirs ...string) map[string]string {
	env := map[string]string{}
	// Load later dirs first so earlier (more specific) dirs override them.
	for i := len(dirs) - 1; i >= 0; i-- {
		d := strings.TrimSpace(dirs[i])
		if d == "" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(d, ".env"))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
			t := strings.TrimSpace(line)
			if t == "" || strings.HasPrefix(t, "#") {
				continue
			}
			t = strings.TrimPrefix(t, "export ")
			k, v, ok := strings.Cut(t, "=")
			if !ok {
				continue
			}
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			if k == "" {
				continue
			}
			if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
				v = v[1 : len(v)-1]
			} else if idx := strings.Index(v, " #"); idx >= 0 {
				v = strings.TrimSpace(v[:idx])
			}
			if v != "" {
				env[k] = v
			}
		}
	}
	return env
}

var envVarRefRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

func resolveEnvString(s string, env map[string]string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return strings.TrimSpace(envVarRefRe.ReplaceAllStringFunc(s, func(match string) string {
		sub := envVarRefRe.FindStringSubmatch(match)
		if len(sub) != 2 {
			return ""
		}
		if v, ok := env[sub[1]]; ok {
			return v
		}
		return os.Getenv(sub[1])
	}))
}

// ---- OpenClaw channel extraction

type openClawBinding struct {
	AgentID string `json:"agentId"`
	Match   struct {
		Channel   string `json:"channel"`
		AccountID string `json:"accountId"`
	} `json:"match"`
}

func extractOpenClawChannels(raw []byte, rootDir, wsDir, agentID string, includeUnassigned bool) []ImportedChannel {
	clean := stripJSONCommentsAndTrailingCommas(raw)
	var doc struct {
		Channels map[string]json.RawMessage `json:"channels"`
		Bindings []openClawBinding          `json:"bindings"`
	}
	if err := json.Unmarshal(clean, &doc); err != nil || len(doc.Channels) == 0 {
		return nil
	}

	env := loadDotEnvFiles(wsDir, rootDir)

	// Build binding filter when explicit bindings exist for multi-agent setups.
	hasBindings := len(doc.Bindings) > 0 && agentID != ""
	boundChannels := map[string]map[string]bool{} // channel -> set of accountIDs ("" means all)
	boundAny := map[string]bool{}                 // channels bound to ANY agent
	for _, b := range doc.Bindings {
		ch := normalizeChannelKey(b.Match.Channel)
		if ch == "" {
			continue
		}
		boundAny[ch] = true
		if strings.EqualFold(b.AgentID, agentID) {
			if boundChannels[ch] == nil {
				boundChannels[ch] = map[string]bool{}
			}
			boundChannels[ch][b.Match.AccountID] = true
		}
	}

	allowChannel := func(platform, accountID string) bool {
		if !hasBindings {
			return includeUnassigned
		}
		if accs, ok := boundChannels[platform]; ok {
			return accs[""] || accs[accountID]
		}
		// Unbound channel goes to the default/first agent only.
		return includeUnassigned && !boundAny[platform]
	}

	var out []ImportedChannel
	for rawKey, rawBody := range doc.Channels {
		platform := normalizeChannelKey(rawKey)
		if platform == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal(rawBody, &obj); err != nil {
			continue
		}
		// Check multi-account map (`accounts: { default: {...}, bot2: {...} }`)
		if accs, ok := asMap(obj["accounts"]); ok && len(accs) > 0 {
			for accID, accRaw := range accs {
				accMap, ok := asMap(accRaw)
				if !ok || !allowChannel(platform, accID) {
					continue
				}
				if ch, ok := parseOpenClawChannelObj(platform, rawKey, obj, accMap, env); ok {
					out = append(out, ch)
				}
			}
			continue
		}
		if !allowChannel(platform, "") {
			continue
		}
		if ch, ok := parseOpenClawChannelObj(platform, rawKey, obj, nil, env); ok {
			out = append(out, ch)
		}
	}
	return out
}

func parseOpenClawChannelObj(platform, rawKey string, parent, acct map[string]any, env map[string]string) (ImportedChannel, bool) {
	getStr := func(keys ...string) string {
		for _, k := range keys {
			if acct != nil {
				if v := resolveEnvString(asString(acct[k]), env); v != "" {
					return v
				}
			}
			if v := resolveEnvString(asString(parent[k]), env); v != "" {
				return v
			}
		}
		return ""
	}
	enabled := true
	if v, ok := parent["enabled"].(bool); ok {
		enabled = v
	}
	if acct != nil {
		if v, ok := acct["enabled"].(bool); ok {
			enabled = v
		}
	}
	allow := filterAllowList(asStringSlice(parent["allowFrom"]))
	if acct != nil {
		if a := filterAllowList(asStringSlice(acct["allowFrom"])); len(a) > 0 {
			allow = a
		}
	}

	switch platform {
	case ChannelFeishu:
		appID := getStr("appId", "app_id")
		secret := getStr("appSecret", "app_secret", "secret")
		if appID == "" || secret == "" {
			return ImportedChannel{}, false
		}
		domain := strings.ToLower(getStr("domain"))
		lark := domain == "lark" || strings.EqualFold(rawKey, "lark")
		label := "飞书"
		if lark {
			label = "Lark"
		}
		return ImportedChannel{
			Platform: ChannelFeishu,
			Label:    label,
			Native:   true,
			Enabled:  enabled,
			AppID:    appID,
			Lark:     lark,
			Allow:    allow,
			Token:    secret,
		}, true

	case ChannelWeCom:
		corpID := getStr("corpId", "corp_id", "corpid")
		agentID := getStr("agentId", "agent_id", "agentid")
		secret := getStr("secret", "corpSecret", "corp_secret", "appSecret")
		if corpID == "" || secret == "" {
			return ImportedChannel{}, false
		}
		return ImportedChannel{
			Platform:       ChannelWeCom,
			Label:          "企业微信",
			Native:         false,
			Enabled:        enabled,
			CorpID:         corpID,
			AgentID:        agentID,
			Allow:          allow,
			Token:          secret,
			CallbackToken:  getStr("token", "callbackToken", "callback_token"),
			EncodingAESKey: getStr("encodingAesKey", "encoding_aes_key"),
		}, true

	case ChannelTelegram:
		tok := getStr("token", "botToken", "bot_token")
		if tok == "" {
			return ImportedChannel{}, false
		}
		return ImportedChannel{
			Platform: ChannelTelegram,
			Label:    "Telegram",
			Native:   true,
			Enabled:  enabled,
			Allow:    allow,
			Token:    tok,
		}, true

	case ChannelDiscord:
		tok := getStr("token", "botToken", "bot_token")
		if tok == "" {
			return ImportedChannel{}, false
		}
		return ImportedChannel{
			Platform: ChannelDiscord,
			Label:    "Discord",
			Native:   true,
			Enabled:  enabled,
			Allow:    allow,
			Token:    tok,
		}, true

	case ChannelSlack:
		botTok := getStr("botToken", "bot_token", "token")
		appTok := getStr("appToken", "app_token")
		if botTok == "" || appTok == "" {
			return ImportedChannel{}, false
		}
		return ImportedChannel{
			Platform: ChannelSlack,
			Label:    "Slack",
			Native:   true,
			Enabled:  enabled,
			Allow:    allow,
			Token:    botTok,
			Aux:      appTok,
		}, true
	}
	return ImportedChannel{}, false
}

// ---- Hermes channel extraction (config.yaml platforms + .env)

func extractHermesChannels(cfg map[string]any, dir, rootDir string) []ImportedChannel {
	env := loadDotEnvFiles(dir, rootDir)
	platforms, _ := asMap(cfg["platforms"])

	platformEnabled := func(name string) bool {
		if platforms == nil {
			return true
		}
		pMap, ok := asMap(platforms[name])
		if !ok {
			return true
		}
		if s := strings.ToLower(asString(pMap["enabled"])); s == "false" || s == "0" || s == "no" {
			return false
		}
		return true
	}
	platformAllow := func(name string) []string {
		if platforms == nil {
			return nil
		}
		pMap, ok := asMap(platforms[name])
		if !ok {
			return nil
		}
		if extra, ok := asMap(pMap["extra"]); ok {
			if a := filterAllowList(asStringSlice(extra["allow_from"])); len(a) > 0 {
				return a
			}
		}
		return filterAllowList(asStringSlice(pMap["allow_from"]))
	}

	var out []ImportedChannel

	// Feishu / Lark
	feishuID := firstNonEmptyStr(env["FEISHU_APP_ID"], env["LARK_APP_ID"])
	feishuSecret := firstNonEmptyStr(env["FEISHU_APP_SECRET"], env["LARK_APP_SECRET"])
	if feishuID != "" && feishuSecret != "" {
		lark := strings.EqualFold(env["FEISHU_DOMAIN"], "lark") || (env["FEISHU_APP_ID"] == "" && env["LARK_APP_ID"] != "")
		label := "飞书"
		if lark {
			label = "Lark"
		}
		out = append(out, ImportedChannel{
			Platform: ChannelFeishu,
			Label:    label,
			Native:   true,
			Enabled:  platformEnabled("feishu"),
			AppID:    feishuID,
			Lark:     lark,
			Allow:    platformAllow("feishu"),
			Token:    feishuSecret,
		})
	}

	// WeCom (企业微信)
	if corpID, secret := env["WECOM_CORP_ID"], firstNonEmptyStr(env["WECOM_SECRET"], env["WECOM_CORP_SECRET"]); corpID != "" && secret != "" {
		out = append(out, ImportedChannel{
			Platform:       ChannelWeCom,
			Label:          "企业微信",
			Native:         false,
			Enabled:        platformEnabled("wecom"),
			CorpID:         corpID,
			AgentID:        env["WECOM_AGENT_ID"],
			Allow:          platformAllow("wecom"),
			Token:          secret,
			CallbackToken:  env["WECOM_TOKEN"],
			EncodingAESKey: env["WECOM_ENCODING_AES_KEY"],
		})
	}

	// Telegram
	if tok := env["TELEGRAM_BOT_TOKEN"]; tok != "" {
		out = append(out, ImportedChannel{
			Platform: ChannelTelegram,
			Label:    "Telegram",
			Native:   true,
			Enabled:  platformEnabled("telegram"),
			Allow:    platformAllow("telegram"),
			Token:    tok,
		})
	}

	// Discord
	if tok := env["DISCORD_BOT_TOKEN"]; tok != "" {
		out = append(out, ImportedChannel{
			Platform: ChannelDiscord,
			Label:    "Discord",
			Native:   true,
			Enabled:  platformEnabled("discord"),
			Allow:    platformAllow("discord"),
			Token:    tok,
		})
	}

	// Slack
	if botTok, appTok := env["SLACK_BOT_TOKEN"], env["SLACK_APP_TOKEN"]; botTok != "" && appTok != "" {
		out = append(out, ImportedChannel{
			Platform: ChannelSlack,
			Label:    "Slack",
			Native:   true,
			Enabled:  platformEnabled("slack"),
			Allow:    platformAllow("slack"),
			Token:    botTok,
			Aux:      appTok,
		})
	}

	return out
}

func normalizeChannelKey(k string) string {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "feishu", "lark":
		return ChannelFeishu
	case "wecom", "wechat-work", "wechat_work", "qywx":
		return ChannelWeCom
	case "telegram", "tg":
		return ChannelTelegram
	case "discord":
		return ChannelDiscord
	case "slack":
		return ChannelSlack
	}
	return ""
}

func filterAllowList(xs []string) []string {
	var out []string
	for _, x := range xs {
		x = strings.TrimSpace(x)
		if x == "" || x == "*" {
			continue
		}
		out = append(out, x)
	}
	return out
}
