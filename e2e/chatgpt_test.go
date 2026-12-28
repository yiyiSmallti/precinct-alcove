//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// Run the bundled login flow and Index, replacing only outbound HTTP.
// No account, browser, API key or public network needed.
func TestChatGPTIndex(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	work := shortTemp(t)
	cfg := testConfig(t, work, app.Config{})
	write := func(path, source string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	quoted := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	// Use the real SDK callback server and state/PKCE verification.
	listener, err := net.Listen("tcp4", "127.0.0.1:1455")
	if err != nil {
		t.Skip("ChatGPT callback port in use")
	}
	listener.Close()
	const sdk = "/@earendil-works/pi-ai/dist/auth/oauth/openai-codex.js"
	loginCfg := cfg
	loginCfg.RuntimeModules = filepath.Join(work, "modules")
	loginCfg.DataDir = filepath.Join(work, "login")
	write(loginCfg.RuntimeModules+sdk, `
 import { pathToFileURL } from 'node:url'
 globalThis.fetch = async (url, {body, headers, redirect}) => {
   if (url.startsWith('https://chatgpt.com/backend-api/codex/models?client_version=')) {
     if (redirect !== 'error' || headers['ChatGPT-Account-Id'] !== 'test-account' || !headers.Authorization.startsWith('Bearer fresh.')) throw Error('incorrect authentication')
     return Response.json({models: [
       {slug:'gpt-new-fixture', visibility:'list',context_window:272000,max_context_window:872000,supported_reasoning_levels:[{effort:'medium'},{effort:'high'}]},
       {slug:'private', visibility:'hide'},
       {slug:'gpt-other-fixture', visibility:'list'}
     ]})
   }
   const renewing = body.get('grant_type') === 'refresh_token'
   if (url !== 'https://auth.openai.com/oauth/token') throw Error('unexpected endpoint')
   if (renewing ? body.get('refresh_token') !== 'fixture-refresh' : body.get('code') !== 'test-code' || !body.get('code_verifier')) throw Error('unexpected request')
   const payload = Buffer.from(JSON.stringify({'https://api.openai.com/auth':{chatgpt_account_id:'test-account'}})).toString('base64url')
   return Response.json({access_token: (renewing ? 'fresh.' : 'test.')+payload+'.test', refresh_token: renewing ? 'rotated' : 'fixture-refresh', expires_in: renewing ? 3600 : 60})
 }
 export const { openaiCodexOAuth } = await import(pathToFileURL(`+quoted(cfg.RuntimeModules+sdk)+`).href)
 `)
	login := testApp(t, work, loginCfg)
	defer login.Close()
	auth, err := login.LoginChatGPT(ctx, func(raw string) {
		u, err := url.Parse(raw)
		if err != nil || u.Query().Get("state") == "" || u.Query().Get("code_challenge_method") != "S256" {
			t.Error("missing OAuth state or PKCE")
			cancel()
			return
		}
		for _, state := range []string{"wrong", u.Query().Get("state")} {
			req, _ := http.NewRequestWithContext(ctx, "GET", "http://127.0.0.1:1455/auth/callback?code=test-code&state="+url.QueryEscape(state), nil)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				cancel()
				return
			}
			page, readErr := io.ReadAll(res.Body)
			res.Body.Close()
			want := "已收到 ChatGPT 授权"
			if state == "wrong" {
				want = "ChatGPT 授权未完成"
			}
			if readErr != nil || !strings.Contains(string(page), want+" · Alcove") || !strings.Contains(string(page), "history.replaceState") || strings.Contains(string(page), "test-code") || strings.Contains(string(page), "Authentication successful") {
				t.Error("unexpected callback page")
			}
			if (state == "wrong" && res.StatusCode != 400) || (state != "wrong" && res.StatusCode != 200) {
				t.Errorf("callback HTTP %d", res.StatusCode)
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if auth.Refresh != "fixture-refresh" {
		t.Fatal("missing refresh token")
	}
	marker := filepath.Join(work, "request-ok")
	cfg.IndexBin = write(filepath.Join(work, "index.mjs"), `
 import { pathToFileURL } from 'node:url'
 import { writeFileSync } from 'node:fs'
 import { zstdDecompressSync } from 'node:zlib'
 process.env.ALCOVE_RUNTIME_MODULES = `+quoted(cfg.RuntimeModules)+`
 globalThis.WebSocket = undefined
 globalThis.fetch = async (url,{headers,body})=>{
   if(headers.get('content-encoding')==='zstd') body=zstdDecompressSync(body)
   if(JSON.parse(body).model !== 'gpt-new-fixture') throw Error('wrong model')
   if(url!=='https://chatgpt.com/backend-api/codex/responses' || headers.get('chatgpt-account-id')!=='test-account' || !headers.get('authorization')?.startsWith('Bearer fresh.')) return new Response('incorrect ChatGPT request',{status:400})
   writeFileSync(`+quoted(marker)+`, 'ok')
   const item={id:'msg_1',type:'message',role:'assistant',content:[]}
   const events=[
     {type:'response.created',response:{id:'r1',status:'in_progress'}},
     {type:'response.output_item.added',item},
     {type:'response.content_part.added',part:{type:'output_text',text:'',annotations:[]}},
     {type:'response.output_text.delta',delta:'ok'},
     {type:'response.output_item.done',item:{...item,content:[{type:'output_text',text:'ok',annotations:[]}]}},
     {type:'response.completed',response:{id:'r1',status:'completed',usage:{input_tokens:5,output_tokens:1,total_tokens:6}}}
   ]
   return new Response(events.map(e=>'data: '+JSON.stringify(e)+'\n\n').join(''),{headers:{'content-type':'text/event-stream'}})
 }
 await import(pathToFileURL(`+quoted(cfg.IndexBin)+`).href)
 `)
	// Force the catalog request to refresh via the same mock SDK.
	// The Index wrapper above uses the full, unmodified model payload.
	cfg.RuntimeModules = loginCfg.RuntimeModules
	a := testApp(t, work, cfg)
	defer a.Close()
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	cr, err := a.Creds.AddChatGPT("ChatGPT", auth)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Bridge.ChatGPTAccess("unknown"); err == nil {
		t.Fatal("unknown runtime obtained token")
	}
	ids, err := a.ChatGPTModels(ctx, cr.ID)
	if err != nil || !slices.Equal(ids, []string{"gpt-new-fixture", "gpt-other-fixture"}) {
		t.Fatalf("account catalog: %v, %v", ids, err)
	}
	saved, err := a.Creds.Get(cr.ID)
	if err != nil {
		t.Fatal(err)
	}
	info := a.ModelInfo(saved, ids[0])
	if info.Context != 272000 || info.Max != 872000 || !slices.Equal(info.Efforts, []string{"medium", "high"}) {
		t.Fatalf("account model metadata: %+v", info)
	}
	if sizes, cur := app.ContextSizes(saved, info); cur != 0 || !slices.Equal(sizes, []int{0, 64000, 128000, 500000, 872000}) {
		t.Fatalf("account context choices: %v, selected %d", sizes, cur)
	}
	if err := a.Creds.SetContext(cr.ID, ids[0], info.Max); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(work, "project")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	w, err := a.CreateWorkspace(ctx, "ChatGPT", dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := a.OpenWorkspace(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p.Spec.ChatGPTCredential != cr.ID || strings.Contains(strings.Join(p.Spec.Env, " "), auth.Refresh) {
		t.Fatal("unsafe credential binding")
	}
	if !strings.Contains(strings.Join(p.Spec.Env, "\n"), `"contextWindow":872000`) {
		t.Fatal("the selected account window did not reach Index")
	}
	if err := turn(ctx, p, "chatgpt-test"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("no authenticated request reached ChatGPT fixture: %v", err)
	}
	if token, err := a.Creds.Key(cr.ID); err != nil || token != "rotated" {
		t.Fatal("refresh was not persisted")
	}
	// A changed account limit must take effect on the next turn even
	// when the model ID and saved selection have not changed.
	if _, err := a.Creds.SaveChatGPTModels(cr.ID, []byte(`[{"id":"gpt-new-fixture","context_window":272000,"max_context_window":500000}]`)); err != nil {
		t.Fatal(err)
	}
	p, err = a.OpenWorkspace(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(p.Spec.Env, "\n"), `"contextWindow":272000`) {
		t.Fatal("an oversized preference did not fall back to the account default")
	}
	if err := turn(ctx, p, "chatgpt-test"); err != nil {
		t.Fatal(err)
	}
	if err := a.Creds.Remove(cr.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Bridge.ChatGPTAccess(p.ID); err == nil {
		t.Fatal("deleted account still accessible")
	}
}
