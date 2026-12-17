//go:build !windows

package app

import (
	"context"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
)

func TestSpaceSleepLayerLeavesSharedRuntime(t *testing.T) {
	a, ws, task, _, _ := modelSwitchApp(t)
	if err := a.Tasks.Put(ws, *task); err != nil {
		t.Fatal(err)
	}
	shared, err := a.openRuntime(context.Background(), ws, task.Runtime, nil)
	if err != nil {
		t.Fatal(err)
	}
	layer, err := a.openRuntime(context.Background(), ws, task.Runtime, &worktree.Info{Name: layerPrefix + task.ID, Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ref := tasks.Ref{Workspace: ws, ID: task.ID}
	release, err := a.spaceUse.acquire(layerUseKey(ws, task.ID), false)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.SleepTask(ref); err == nil {
		t.Fatal("slept while opening layer")
	}
	release()
	if err = a.SleepTask(ref); err != nil {
		t.Fatal(err)
	}
	if a.Runtimes.Get(shared.Spec.Key()) != shared || a.Runtimes.Get(layer.Spec.Key()) != nil {
		t.Fatal(a.Runtimes.Keys())
	}
}
