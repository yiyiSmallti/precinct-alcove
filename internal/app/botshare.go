package app

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
)

// Sharing bots and the organisation's (ADR 0012 design 8, phase B6).
//
//   - Export packs a bot made here (self or imported) as <名字>.alcovebot,
//     without memory/, home/ and secrets.
//   - Import stages a package under bots/.imports/<id>/ and shows the same
//     add-contact page as 造 bot's: source 导入, and none of the boxes the
//     exporter ticked (send auto, network *) come along ticked. The
//     importing device is the bot's home.
//   - The organisation distributes bots through its policy (alcove_bots.bots,
//     each package signed with a key of alcove_plugins.org_public_keys).
//     They wait on the same page with source 组织 and, once confirmed, live
//     under bot-org/bots/<id>/: the organisation's, run by its engine
//     (contact id org:<id>), gone when the member leaves.
//
// The policy's alcove_bots also says whether the member's own bots run on
// this device at all (enabled) and whether packages may be imported
// (import: allow|deny).

// Draft keys on the add-contact page of shared bots.
const (
	importKey = "import:"
	orgKey    = "org:"
)

// OrgBotDir is the organisation's bot workspace under the data dir; its
// bots/ holds the bots the organisation distributes and the coding bot's
// organisation instance.
const OrgBotDir = "bot-org"

// OrgCodeID is the coding bot's organisation instance (design 8): not a
// contact; its cards show 编码（组织）.
const OrgCodeID = orgKey + "code"

// MaxOrgPackage caps one bot the organisation distributes: the packages
// travel in the policy, which Alcove keeps within 1 MiB (Cloister's contract
// alcove_bots.bots[].package).
const MaxOrgPackage = 512 << 10

// OrgCodeName is how the board names it.
const OrgCodeName = "Mason（组织）"

// botPolicy is the policy's alcove_bots, read each time.
type botPolicy struct {
	// Member is set when an organisation's policy is applied here.
	Member bool
	// Own is whether the member's own bots (self, imported) run here.
	Own    bool
	Import bool
	Bots   []orgBotEntry
	Keys   []ed25519.PublicKey
	// OrgID is the organisation's id; DevicesOwn is alcove_bots.devices:
	// own (bots run only on the member's own devices).
	OrgID      string
	DevicesOwn bool
	// OrgUserID is the member this device belongs to; ClaimKeys check the
	// member claims of the member's other devices (_snapshot.member_claim_keys,
	// orgclaim.go).
	OrgUserID string
	ClaimKeys []ed25519.PublicKey
	// MemberIssues is alcove_bots.member_bots_take_code_issues on a member
	// device whose own bots run: the member's own bots that declare
	// orgIssues may take the organisation's matching code Issues here, and
	// the Issues' text, comments, code and task records then reach their
	// personal store and memory (orgissues.go).
	MemberIssues bool
	// Problem is why the organisation's bots did not come with the policy
	// (alcove_bots.bots_error, set by the cloister plugin when they did not
	// fit the policy's 1 MiB).
	Problem string
	// Broken is set when the policy could not be read: nothing is imported
	// or distributed until it can.
	Broken bool
}

type orgBotEntry struct {
	Package string `json:"package"` // base64 of the .alcovebot
	Sig     string `json:"sig"`     // base64 Ed25519 over the package's SHA-256
}

func (a *App) botPolicy() botPolicy {
	out := botPolicy{Own: true, Import: true}
	raw, err := a.Sidecars.Settings.Read(sidecar.PolicyNS)
	if err != nil {
		return botPolicy{Member: true, Broken: true}
	}
	if len(raw) == 0 || string(raw) == "null" {
		return out
	}
	var pol struct {
		Snapshot struct {
			OrgID     string   `json:"org_id"`
			OrgUserID string   `json:"org_user_id"`
			ClaimKeys []string `json:"member_claim_keys"`
		} `json:"_snapshot"`
		Bots struct {
			Enabled *bool         `json:"enabled"`
			Import  string        `json:"import"`
			Devices string        `json:"devices"`
			Bots    []orgBotEntry `json:"bots"`
			Error   string        `json:"bots_error"`
			// MemberIssues is member_bots_take_code_issues: on only when it
			// is true, and anything else in it leaves the rest of the policy be.
			MemberIssues json.RawMessage `json:"member_bots_take_code_issues"`
		} `json:"alcove_bots"`
		Plugins struct {
			Keys []string `json:"org_public_keys"`
		} `json:"alcove_plugins"`
	}
	if err := json.Unmarshal(raw, &pol); err != nil {
		return botPolicy{Member: true, Broken: true}
	}
	out.Member, out.OrgID, out.OrgUserID = pol.Snapshot.OrgID != "", pol.Snapshot.OrgID, pol.Snapshot.OrgUserID
	for _, k := range pol.Snapshot.ClaimKeys {
		if pk, err := base64.StdEncoding.DecodeString(k); err == nil && len(pk) == ed25519.PublicKeySize {
			out.ClaimKeys = append(out.ClaimKeys, ed25519.PublicKey(pk))
		}
	}
	// enabled: false stops the member's own brains (self-made and imported
	// bots, and importing more); the organisation's bots are not those.
	if pol.Bots.Enabled != nil && !*pol.Bots.Enabled {
		out.Own, out.Import = false, false
	}
	if pol.Bots.Import == "deny" {
		out.Import = false
	}
	out.DevicesOwn = pol.Bots.Devices == "own"
	if out.Member {
		out.Bots, out.Problem = pol.Bots.Bots, pol.Bots.Error
		out.MemberIssues = out.Own && string(pol.Bots.MemberIssues) == "true"
	}
	for _, k := range pol.Plugins.Keys {
		if pk, err := sig.ParsePublicKey(k); err == nil {
			out.Keys = append(out.Keys, pk)
		}
	}
	return out
}

// OrgBotsProblem is why the organisation's bots did not come with its
// policy this time ("" when they did): shown where the add-contact pages
// of distributed bots are.
func (a *App) OrgBotsProblem() string { return a.botPolicy().Problem }

// ownBotsOff reports whether the policy keeps the member's own bots from
// running here.
func (a *App) ownBotsOff(b bots.Bot) bool {
	if b.Source != bots.SourceSelf && b.Source != bots.SourceImported {
		return false
	}
	return !a.botPolicy().Own
}

// ---- export and import

// ExportBot packs a bot made or imported here: (archive, file name).
func (a *App) ExportBot(id string) ([]byte, string, error) {
	b, err := a.Bots.Get(id)
	if err != nil {
		return nil, "", err
	}
	if b.Source != bots.SourceSelf && b.Source != bots.SourceImported {
		return nil, "", fmt.Errorf("「%s」随 Alcove 或组织而来，不能导出", b.SoulName)
	}
	return a.Bots.Export(id)
}

// ImportBot stages a package for the add-contact page and returns the page.
func (a *App) ImportBot(ctx context.Context, data []byte, fileName string) (bots.Page, error) {
	pol := a.botPolicy()
	switch {
	case pol.Broken:
		return bots.Page{}, errors.New("组织策略读不出来，先不导入 bot")
	case !pol.Import:
		return bots.Page{}, errors.New("组织策略不允许导入 bot（alcove_bots.import: deny）")
	}
	p, err := bots.ReadPackage(data)
	if err != nil {
		return bots.Page{}, err
	}
	if p.Def.Source == bots.SourceFirstParty || slices.Contains(firstPartyIDs, p.Def.ID) {
		return bots.Page{}, fmt.Errorf("「%s」是随 Alcove 带的 bot，不能导入", p.Def.Name)
	}
	if cur, err := a.Bots.Get(p.Def.ID); err == nil {
		return bots.Page{}, fmt.Errorf("联系人里已经有「%s」（%s），先删掉它再导入", cur.SoulName, cur.ID)
	}
	unlock, err := a.lockDraft(importKey + p.Def.ID)
	if err != nil {
		return bots.Page{}, err
	}
	defer unlock()
	st, err := a.imports.Stage(p, bots.SourceImported, filepath.Base(fileName), a.now())
	if err != nil {
		return bots.Page{}, err
	}
	check := a.imports.Check(st.ID, a.installedPlugins(), false, nil)
	st.Check = &check
	if err := a.imports.SaveState(st); err != nil {
		return bots.Page{}, err
	}
	a.botsChanged()
	return a.sharedPage(a.imports, importKey, st, nil)
}

var firstPartyIDs = []string{"code", "maker"}

// sharedPage is the add-contact page of a staged package.
func (a *App) sharedPage(w *bots.Workshop, key string, st bots.DraftState, old *bots.Def) (bots.Page, error) {
	d, err := w.Def(st.ID)
	if err != nil {
		return bots.Page{}, err
	}
	spec, _ := os.ReadFile(filepath.Join(w.Dir(st.ID), "BOT.md"))
	p := bots.BuildPage(st, d, old, string(spec))
	p.Stamp, p.Draft, p.Version, p.Origin = bots.ImportStamp(st), key+st.ID, d.Version, st.Origin
	if old != nil {
		p.Base = old.Version
	}
	return p, nil
}

// BotImportPages are the add-contact pages of imported and distributed
// bots waiting for the owner.
func (a *App) BotImportPages() []bots.Page {
	var out []bots.Page
	for _, src := range []struct {
		w   *bots.Workshop
		key string
	}{{a.imports, importKey}, {a.orgIncoming, orgKey}} {
		list, _ := src.w.Drafts()
		for _, st := range list {
			if st.Stage != bots.StageProposed {
				continue
			}
			var old *bots.Def
			if src.key == orgKey {
				if b, err := a.OrgBots.Get(st.ID); err == nil {
					old = &b.Def
				}
			}
			if p, err := a.sharedPage(src.w, src.key, st, old); err == nil {
				out = append(out, p)
			}
		}
	}
	return out
}

func (a *App) sharedDraft(draft string) (*bots.Workshop, string, error) {
	switch {
	case strings.HasPrefix(draft, importKey):
		return a.imports, strings.TrimPrefix(draft, importKey), nil
	case strings.HasPrefix(draft, orgKey):
		return a.orgIncoming, strings.TrimPrefix(draft, orgKey), nil
	}
	return nil, "", fmt.Errorf("没有这张确认页：%s", draft)
}

// ConfirmBotImport is the owner's 确认 on an imported or distributed bot's
// page: checked once more, only the ticked boxes kept, and the bot becomes
// a contact whose home is this device.
func (a *App) ConfirmBotImport(ctx context.Context, draft, stamp string, ticks map[string]bool) (bots.Bot, error) {
	w, id, err := a.sharedDraft(draft)
	if err != nil {
		return bots.Bot{}, err
	}
	unlock, err := a.lockDraft(draft)
	if err != nil {
		return bots.Bot{}, err
	}
	defer unlock()
	st, err := w.State(id)
	if err != nil {
		return bots.Bot{}, err
	}
	if st.Stage != bots.StageProposed {
		return bots.Bot{}, fmt.Errorf("%s 不在确认页（%s）", draft, st.Stage)
	}
	if stamp != bots.ImportStamp(st) {
		return bots.Bot{}, fmt.Errorf("确认页已经过期：%s 在这期间换了一份，请重新打开确认页", draft)
	}
	pol := a.botPolicy()
	if w == a.imports && !pol.Import {
		return bots.Bot{}, errors.New("组织策略不允许导入 bot（alcove_bots.import: deny）")
	}
	if w == a.orgIncoming && !a.distributed(pol, id, st.Digest) {
		return bots.Bot{}, errors.New("组织已经不再下发这个 bot")
	}
	check := w.Check(id, a.installedPlugins(), false, nil)
	if !check.OK {
		st.Check = &check
		_ = w.SaveState(st)
		return bots.Bot{}, fmt.Errorf("加为联系人前的检查没过：%s", strings.Join(check.Errors, "；"))
	}
	d, err := w.Def(id)
	if err != nil {
		return bots.Bot{}, err
	}
	if w == a.imports {
		defer a.useBot(id)()
		if _, err := a.Bots.Get(id); err == nil {
			return bots.Bot{}, fmt.Errorf("联系人里已经有 %q", id)
		}
	}
	d = bots.ApplyTicks(d, ticks)
	d.Home = a.Identity.ID
	b, err := w.Install(d)
	if err != nil {
		return bots.Bot{}, err
	}
	if w == a.imports {
		if mem, ok, err := bots.LoadStagedMemory(w.Dir(id)); err == nil && ok {
			if err := bots.ApplyImportedMemory(b.Dir, mem); err != nil {
				return bots.Bot{}, fmt.Errorf("写入继承记忆失败：%w", err)
			}
		}
		a.applyStagedChannels(b.ID, id)
	}
	if w == a.orgIncoming {
		a.setDistributed(id, st.Digest)
	}
	_ = w.Discard(id)
	a.registryChanged()
	return b, nil
}

// DeclineBotImport turns an imported or distributed bot's page down.
func (a *App) DeclineBotImport(draft string) error {
	w, id, err := a.sharedDraft(draft)
	if err != nil {
		return err
	}
	unlock, err := a.lockDraft(draft)
	if err != nil {
		return err
	}
	defer unlock()
	st, err := w.State(id)
	if err != nil {
		return err
	}
	if w == a.orgIncoming {
		// Declined: the same package is not offered again.
		st.Stage, st.Updated = bots.StageDeclined, a.now()
		err = w.SaveState(st)
	} else {
		if a.cfg.Secrets != nil {
			_ = a.cfg.Secrets.Delete(stagedChannelsSecretKey(id))
		}
		err = w.Discard(id)
	}
	a.botsChanged()
	return err
}

// ---- the organisation's bots

func (a *App) distributedFile() string { return filepath.Join(a.OrgBots.Dir, ".distributed.json") }

func (a *App) distributedDigests() map[string]string {
	m := map[string]string{}
	_ = fsutil.ReadJSON(a.distributedFile(), &m)
	return m
}

func (a *App) setDistributed(id, digest string) {
	m := a.distributedDigests()
	if digest == "" {
		delete(m, id)
	} else {
		m[id] = digest
	}
	if err := os.MkdirAll(a.OrgBots.Dir, 0o700); err == nil {
		_ = fsutil.WriteJSON(a.distributedFile(), m, 0o600)
	}
}

// orgPackages are the policy's packages whose signature an organisation
// key verifies, by bot id; the rest are logged and left out.
func (a *App) orgPackages(pol botPolicy) map[string]bots.Package {
	out := map[string]bots.Package{}
	for i, e := range pol.Bots {
		data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(e.Package))
		if err != nil {
			a.pluginLog("host", "warn", fmt.Sprintf("组织下发的第 %d 个 bot 不是 base64", i+1))
			continue
		}
		if len(data) > MaxOrgPackage {
			a.pluginLog("host", "warn", fmt.Sprintf("组织下发的第 %d 个 bot 有 %d 字节，超过策略里一个 bot 包的上限 %d 字节（策略整体只能有 1 MiB）", i+1, len(data), MaxOrgPackage))
			continue
		}
		sum := sha256.Sum256(data)
		if _, err := sig.VerifyDigest(sum[:], []byte(e.Sig), fmt.Sprintf("alcove_bots.bots[%d].sig", i), pol.Keys); err != nil {
			a.pluginLog("host", "warn", fmt.Sprintf("组织下发的第 %d 个 bot 验签不过：%v", i+1, err))
			continue
		}
		p, err := bots.ReadPackage(data)
		if err != nil {
			a.pluginLog("host", "warn", fmt.Sprintf("组织下发的第 %d 个 bot：%v", i+1, err))
			continue
		}
		if slices.Contains(firstPartyIDs, p.Def.ID) {
			a.pluginLog("host", "warn", "组织下发的 bot 不能用第一方 bot 的 id "+p.Def.ID)
			continue
		}
		out[p.Def.ID] = p
	}
	return out
}

// distributed reports whether the policy still distributes id as digest.
func (a *App) distributed(pol botPolicy, id, digest string) bool {
	p, ok := a.orgPackages(pol)[id]
	return ok && p.Digest == digest
}

// syncOrgBots follows the policy: a new or changed package waits on the
// add-contact page (source 组织); an installed bot the policy no longer
// distributes is removed with its memory, which is the organisation's.
func (a *App) syncOrgBots() {
	pol := a.botPolicy()
	if pol.Broken {
		return
	}
	want := a.orgPackages(pol)
	installed := a.distributedDigests()
	changed := false
	for id, p := range want {
		if installed[id] == p.Digest {
			continue
		}
		if st, err := a.orgIncoming.State(id); err == nil && st.Digest == p.Digest {
			continue // already waiting, or declined
		}
		unlock, err := a.lockDraft(orgKey + id)
		if err != nil {
			continue
		}
		st, err := a.orgIncoming.Stage(p, bots.SourceOrg, "组织", a.now())
		if err == nil {
			check := a.orgIncoming.Check(id, a.installedPlugins(), false, nil)
			st.Check = &check
			err = a.orgIncoming.SaveState(st)
		}
		unlock()
		if err != nil {
			a.pluginLog("host", "warn", "组织下发的 bot "+id+"："+err.Error())
			continue
		}
		changed = true
	}
	// Packages held back because they did not fit the policy are not
	// withdrawn: the bots already here stay until the policy says so.
	if pol.Problem == "" {
		list, _ := a.OrgBots.List()
		for _, b := range list {
			if _, ok := want[b.ID]; ok {
				continue
			}
			if err := a.OrgBots.Remove(b.ID, true); err == nil {
				a.setDistributed(b.ID, "")
				changed = true
			}
		}
		drafts, _ := a.orgIncoming.Drafts()
		for _, st := range drafts {
			if _, ok := want[st.ID]; !ok {
				_ = a.orgIncoming.Discard(st.ID)
				changed = true
			}
		}
	}
	// Joining or leaving the organisation, or its policy turning the
	// member's own bots on or off or letting them take its code Issues,
	// changes which bots the brain runs and what it is told of them.
	key := fmt.Sprintf("%t/%t/%t/%s", pol.Member, pol.Own, pol.MemberIssues, pol.Problem)
	a.bots.mu.Lock()
	moved := a.bots.policy != key
	a.bots.policy = key
	a.bots.mu.Unlock()
	if moved && pol.Problem != "" {
		a.pluginLog("host", "warn", "组织下发的 bot 这次没有下发："+pol.Problem)
	}
	if changed || moved {
		a.registryChanged()
	}
}

// orgContactID is the contact id of an organisation's bot here.
func orgContactID(id string) string { return orgKey + id }
