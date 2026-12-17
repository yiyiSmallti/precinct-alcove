package app

import (
	"context"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/projectsecrets"
)

func TestProjectSecretsReadyForArchiveDoesNotResolveOnePassword(t *testing.T) {
	a, _ := newTask41App(t)
	w, err := a.Workspaces.Create("项目", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SaveProjectSecret(w.ID, projectsecrets.Entry{
		Name: "OP_TOKEN", Provider: projectsecrets.ProviderOnePassword, Reference: "op://vault/item/token", Required: true,
	}, ""); err != nil {
		t.Fatal(err)
	}
	calls := 0
	a.SecretResolver = projectsecrets.NewResolver(projectsecrets.Options{
		Run: func(context.Context, string, []string, []byte) (projectsecrets.CommandResult, error) {
			calls++
			return projectsecrets.CommandResult{Stdout: []byte("should-not-run")}, nil
		},
	})
	if a.ProjectSecretsReadyForArchive(w.ID) {
		t.Fatal("workspace with an unresolved 1Password secret reported ready to archive")
	}
	if calls != 0 {
		t.Fatalf("checking archive readiness ran %d provider command(s), want 0 (must not pop a 1Password login)", calls)
	}
	// A host-vault literal is preloaded from the keychain and can be ready
	// without resolving any external provider.
	w2, err := a.Workspaces.Create("项目2", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SaveProjectSecret(w2.ID, projectsecrets.Entry{
		Name: "VAULT_TOKEN", Provider: projectsecrets.ProviderVault, Required: true,
	}, "vault-saved-secret-8251"); err != nil {
		t.Fatal(err)
	}
	if !a.ProjectSecretsReadyForArchive(w2.ID) {
		t.Fatal("host-vault-only workspace should be ready after preloading its keychain value")
	}
	if calls != 0 {
		t.Fatalf("host-vault readiness check ran %d provider command(s), want 0", calls)
	}
}
