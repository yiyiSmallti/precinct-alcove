package app

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/orgclaim"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// Member claims (Charter ADR 0012 design 8, B7). The organisation's bots,
// their conversations and cards go between the devices of one member of
// one organisation only, and a device proves it is one with a claim
// Cloister signed, not by saying so: the cloister plugin writes this
// device's claim to policy/member, and every request about the
// organisation's bots, a snapshot asked for and answered with them, and a
// line of their conversation pushed carries it (orgClaim). The other side
// checks it against the keys of its own policy (_snapshot.member_claim_keys):
// signed, not expired, its organisation and member, and for the very mesh
// identity the request came over.

// MemberNS is where the cloister plugin keeps this device's claim.
const MemberNS = sidecar.PolicyNS + "/member"

// myPublicKey is this device's mesh public key as claims name it.
func (a *App) myPublicKey() string {
	if a.Mesh == nil || len(a.Mesh.PrivateKey) != ed25519.PrivateKeySize {
		return ""
	}
	return base64.StdEncoding.EncodeToString(a.Mesh.PrivateKey.Public().(ed25519.PublicKey))
}

// myClaim is this device's member claim, "" when it has none that holds
// now for this organisation, member and mesh identity: such a device shows
// nothing, and the member's other devices share none of the organisation's
// bots with it.
func (a *App) myClaim() string {
	pol := a.botPolicy()
	if !pol.Member || pol.OrgID == "" {
		return ""
	}
	raw, err := a.Sidecars.Settings.Read(MemberNS)
	if err != nil || len(raw) == 0 {
		return ""
	}
	var v struct {
		Claim string `json:"claim"`
	}
	if json.Unmarshal(raw, &v) != nil || v.Claim == "" {
		return ""
	}
	if !a.claimFits(pol, v.Claim, a.Identity.ID, a.myPublicKey()) {
		return ""
	}
	return v.Claim
}

// claimFor is this device's claim for a request about bot (or card
// assignee): only the organisation's need one, and a device that is only
// paired never learns which organisation and member this one is.
func (a *App) claimFor(bot string) string {
	if !isOrgBot(bot) {
		return ""
	}
	return a.myClaim()
}

// orgFor is the organisation a request about bot names: only the
// organisation's bots' requests name it.
func (a *App) orgFor(bot string) string {
	if !isOrgBot(bot) {
		return ""
	}
	return a.myOrg()
}

// claimFits reports whether claim is a member claim of this device's
// organisation and member, holding now, for the mesh device device with
// public key pub.
func (a *App) claimFits(pol botPolicy, claim, device, pub string) bool {
	if claim == "" || pol.OrgID == "" || pol.OrgUserID == "" || device == "" || pub == "" {
		return false
	}
	c, err := orgclaim.Verify(claim, pol.ClaimKeys, a.now())
	return err == nil && c.OrgID == pol.OrgID && c.OrgUserID == pol.OrgUserID && c.MeshDeviceID == device && c.MeshPublicKey == pub
}

// orgCaller reports whether a request of device may touch the
// organisation's bots and cards: device must be a full-control desktop the
// mesh authenticated (orgDevice) and claim its member claim. A claim that
// checks out is remembered, so this device pushes the organisation's lines
// to it (memberPeer).
func (a *App) orgCaller(device, claim string) bool {
	pol := a.botPolicy()
	if !pol.Member || a.Mesh == nil {
		return false
	}
	p, ok, err := a.Mesh.Peers.Get(device)
	if err != nil || !ok || !orgDevice(*p) || !a.claimFits(pol, claim, p.DeviceID, p.PublicKey) {
		return false
	}
	a.memberClaimsMu.Lock()
	if a.memberClaims == nil {
		a.memberClaims = map[string]string{}
	}
	a.memberClaims[device] = claim
	a.memberClaimsMu.Unlock()
	return true
}

// memberPeer reports whether p last showed a member claim that still holds:
// a line of the organisation's bots is pushed to it.
func (a *App) memberPeer(p mesh.TrustedPeer) bool {
	a.memberClaimsMu.Lock()
	claim := a.memberClaims[p.DeviceID]
	a.memberClaimsMu.Unlock()
	return orgDevice(p) && a.claimFits(a.botPolicy(), claim, p.DeviceID, p.PublicKey)
}

// orgDevice reports whether an authenticated peer may be one of the
// member's devices for the organisation's bots at all: a full-control
// desktop of the same account, not a phone and not one only paired by code.
// Only such a device is shown this device's claim, which names the
// organisation, member and Cloister device; membership itself is the
// claim's to prove.
func orgDevice(p mesh.TrustedPeer) bool {
	return p.Role == mesh.RoleFull && !p.ControllerOnly && sameAccount(&p)
}

// memberClaimState is the checked member claims kept on App.
type memberClaimState struct {
	// claims are the member claims the member's other devices last showed
	// that checked out, by device (orgclaim.go).
	memberClaimsMu sync.Mutex
	memberClaims   map[string]string
}
