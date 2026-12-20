package app

import (
	"context"
	"slices"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// A task's own model: the alcove command starts Index conversations and
// workers on a model it names. The task keeps it, and its runtime is a
// process of its own (runtime.Key.Pick), so the settings' choice and what
// runs on it stay as they are.

type modelPickKey struct{}

func withModelPick(ctx context.Context, p *tasks.ModelPick) context.Context {
	if p == nil {
		return ctx
	}
	return context.WithValue(ctx, modelPickKey{}, p)
}

func modelPickFrom(ctx context.Context) *tasks.ModelPick {
	p, _ := ctx.Value(modelPickKey{}).(*tasks.ModelPick)
	return p
}

// UsablePick is p while its credential is there and still offers the model,
// else nil: the task goes on with what the settings choose.
func (a *App) UsablePick(p *tasks.ModelPick) *tasks.ModelPick {
	if p == nil {
		return nil
	}
	if m := a.usableBotModel(&BotModel{Credential: p.Credential, Model: p.Model}); m == nil || m.Model == "" {
		return nil
	}
	return p
}

func (rc *runtimeCmd) usePick(p *tasks.ModelPick) {
	if rc.pick = p; p != nil {
		rc.botModel = &BotModel{Credential: p.Credential, Model: p.Model}
	}
}

func (rc *runtimeCmd) pickKey() string {
	if rc.pick == nil {
		return ""
	}
	return rc.pick.Credential + "\n" + rc.pick.Model + "\n" + rc.pick.Effort
}

// indexPick reads --model and --effort for Index: a model of the user's
// credentials by its id, or as <account>/<id> when several offer it. w, when
// known, must be one whose model is the user's to choose.
func (a *App) indexPick(w *workspace.Workspace, model, effort string) (*tasks.ModelPick, error) {
	if model == "" && effort == "" {
		return nil, nil
	}
	if model == "" {
		return nil, refuse("invalid_argument", "", "--effort 要和 --model 一起写")
	}
	if w != nil && w.OwnerName() != workspace.Personal {
		return nil, refuse("invalid_argument", "去掉 --model 和 --effort", "组织工作区用组织指定的模型")
	}
	list, err := a.Creds.List()
	if err != nil {
		return nil, err
	}
	st, err := a.Settings()
	if err != nil {
		return nil, err
	}
	var found []credentials.Credential
	var names []string
	id := model
	for _, cr := range list {
		for _, m := range credentials.EnabledModels(cr) {
			switch {
			case m == model:
				found, names = append(found, cr), append(names, cr.Label+"/"+m)
			case cr.Label+"/"+m == model:
				found, names, id = append(found, cr), append(names, cr.Label+"/"+m), m
			}
		}
	}
	// The same model on the default account is that one.
	if i := slices.IndexFunc(found, func(cr credentials.Credential) bool { return cr.ID == st.DefaultCredential }); i >= 0 {
		found = found[i : i+1]
	}
	switch {
	case len(found) == 0:
		return nil, refuse("model_not_found", "用 agent models --agent index 查看", "没有启用模型「%s」", model)
	case len(found) > 1:
		return nil, refuse("model_ambiguous", "写成其中一个："+strings.Join(names, "、"), "有 %d 个账户都有模型「%s」", len(found), model)
	}
	if efforts := a.ModelInfo(found[0], id).Efforts; effort != "" && !slices.Contains(efforts, effort) {
		next := "去掉 --effort"
		if len(efforts) > 0 {
			next = "可选：" + strings.Join(efforts, "、")
		}
		return nil, refuse("invalid_argument", next, "模型「%s」没有推理强度「%s」", id, effort)
	}
	return &tasks.ModelPick{Credential: found[0].ID, Model: id, Effort: effort}, nil
}
