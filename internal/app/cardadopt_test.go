package app

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func adoptReq(by, key, title string) sidecar.AdoptCardRequest {
	return sidecar.AdoptCardRequest{By: by, Key: key, Title: title, Body: "正文", DoneMeans: "有测试", UserWords: "原话", Executor: "index"}
}

func TestAdoptCardIdentityAndDedupe(t *testing.T) {
	root := t.TempDir()
	a, db := scheduledApp(t, root)
	ctx := context.Background()
	for _, bad := range []sidecar.AdoptCardRequest{
		adoptReq("", "k1", "无身份"),
		adoptReq("me", "k1", "主人"),
		adoptReq("org:index", "k1", "组织"),
		adoptReq("bot:", "k1", "空 bot"),
		adoptReq("bot:nobody", "k1", "不存在"),
		{By: "index", Key: "", Title: "无 key"},
	} {
		if _, err := a.AdoptCard(ctx, bad); err == nil {
			t.Fatalf("accepted invalid adopt: %+v", bad)
		}
	}
	if got, _ := a.Board.List(); len(got) != 0 {
		t.Fatalf("invalid adopts made cards: %+v", got)
	}
	first, err := a.AdoptCard(ctx, adoptReq("index", "ticket-1", "认领的活"))
	if err != nil {
		t.Fatal(err)
	}
	if first.Assignee != "index" || first.Origin != "index" || first.State != board.Running || !first.Delivered ||
		first.Executor != "index" || first.Checker != "" || first.AdoptKey != "ticket-1" ||
		first.DoneMeans != "有测试" || first.UserWords != "原话" || first.Home != a.Identity.ID {
		t.Fatalf("adopted card fields: %+v", first)
	}
	if _, ok := db.Get(cardJob(first)); ok {
		t.Fatal("adopted card entered the scheduler")
	}
	again, err := a.AdoptCard(ctx, adoptReq("index", "ticket-1", "改标题也返回同一张"))
	if err != nil || again.ID != first.ID {
		t.Fatalf("repeat adopt: %+v %v", again, err)
	}
	// Concurrent calls with one key make one card.
	const n = 8
	ids := make(chan string, n)
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := a.AdoptCard(ctx, adoptReq("index", "ticket-2", "并发"))
			if err != nil {
				t.Error(err)
				return
			}
			ids <- c.ID
		}()
	}
	wg.Wait()
	close(ids)
	var one string
	for id := range ids {
		if one == "" {
			one = id
		} else if id != one {
			t.Fatalf("concurrent adopt made two cards: %s and %s", one, id)
		}
	}
	if list, _ := a.Board.List(); len(list) != 2 {
		t.Fatalf("board has %d cards, want 2: %+v", len(list), list)
	}
	botCard, err := a.AdoptCard(ctx, adoptReq("bot:code", "ticket-bot", "bot 认领"))
	if err != nil {
		t.Fatal(err)
	}
	if botCard.Assignee != "code" || botCard.Origin != "bot:code" || botCard.Checker != "" || botCard.Executor != "index" {
		t.Fatalf("bot adopted card: %+v", botCard)
	}
	a.Close()

	a, err = New(Config{DataDir: root, Secrets: credentials.FileSecrets{Dir: root}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	after, err := a.AdoptCard(ctx, adoptReq("index", "ticket-1", "重启后"))
	if err != nil || after.ID != first.ID {
		t.Fatalf("restart repeated call made another card: %+v %v", after, err)
	}
	if list, _ := a.Board.List(); len(list) != 3 {
		t.Fatalf("restart changed card count: %d", len(list))
	}
	out, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: first.ID, State: board.Done, Note: "插件报完成"})
	if err != nil || out.(board.Card).State != board.Done {
		t.Fatalf("adopted card update after restart: %+v %v", out, err)
	}
}

func TestAdoptCardOwnerActionsAndNoScheduling(t *testing.T) {
	root := t.TempDir()
	a, db := scheduledApp(t, root)
	ctx := context.Background()
	c, err := a.AdoptCard(ctx, adoptReq("index", "ticket-actions", "执行中的活"))
	if err != nil {
		t.Fatal(err)
	}
	// The pump does not hand an adopted card to the scheduler again, and a
	// restart leaves it with the plugin.
	a.deliverLocal(ctx)
	a.restoreSchedule(db)
	if _, ok := db.Get(cardJob(c)); ok {
		t.Fatal("pump scheduled an adopted card")
	}
	if got, _ := a.Board.Get(c.ID); got.State != board.Running || !got.Delivered {
		t.Fatalf("pump changed adopted card: %+v", got)
	}
	// The owner's answer reaches the plugin and leaves the card running.
	out, err := a.applyCardAction(ctx, mesh.CardUpdateRequest{ID: c.ID, Action: "answer", AnswerID: "a1", Text: "换这边"})
	if err != nil || out.State != board.Running || len(out.Answers) != 1 || out.Answers[0].Text != "换这边" || !out.Delivered {
		t.Fatalf("answer on adopted card: %+v %v", out, err)
	}
	// Retry says clearly that the plugin owns the work instead of queueing it,
	// naming who runs it rather than its raw origin id.
	soul, _ := a.Personal.Soul()
	indexName := soul.Name
	if indexName == "" {
		indexName = "Index"
	}
	if _, err := a.applyCardAction(ctx, mesh.CardUpdateRequest{ID: c.ID, Action: "retry"}); err == nil || !strings.Contains(err.Error(), "自己执行") ||
		!strings.Contains(err.Error(), indexName) || strings.Contains(err.Error(), "由 index") {
		t.Fatalf("retry on adopted card did not name Index (%q): %v", indexName, err)
	}
	if _, err := a.PutBot(bots.Def{ID: "writer", Name: "小文", Source: bots.SourceSelf, Home: a.Identity.ID}, "# 小文\n"); err != nil {
		t.Fatal(err)
	}
	botWork, err := a.AdoptCard(ctx, adoptReq("bot:writer", "ticket-writer-retry", "小文的活"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.applyCardAction(ctx, mesh.CardUpdateRequest{ID: botWork.ID, Action: "retry"}); err == nil ||
		!strings.Contains(err.Error(), "小文") || strings.Contains(err.Error(), "bot:writer") {
		t.Fatalf("retry on bot adopted card did not name the bot: %v", err)
	}
	if a.cardStalled(botWork) {
		t.Fatal("adopted card reported stalled")
	}
	if got, _ := a.Board.Get(c.ID); got.State != board.Running {
		t.Fatalf("retry changed adopted card: %+v", got)
	}
	if out, err = a.applyCardAction(ctx, mesh.CardUpdateRequest{ID: c.ID, Action: "cancel"}); err != nil || out.State != board.Cancelled {
		t.Fatalf("cancel on adopted card: %+v %v", out, err)
	}
	if _, ok := db.Get(cardJob(c)); ok {
		t.Fatal("cancelled adopted card has a job")
	}
	a.Close()

	a, db = scheduledApp(t, root)
	defer a.Close()
	// The plugin can still report after the restart; the card stays adopted.
	adopted, err := a.AdoptCard(ctx, adoptReq("index", "ticket-after", "重启后的活"))
	if err != nil {
		t.Fatal(err)
	}
	a.restoreSchedule(db)
	if _, ok := db.Get(cardJob(adopted)); ok {
		t.Fatal("restart scheduled an adopted card")
	}
	if updated, err := a.cardsUpdate(ctx, sidecar.CardUpdate{ID: adopted.ID, State: board.Done, Note: "做完了"}); err != nil || updated.(board.Card).State != board.Done {
		t.Fatalf("plugin report after restart: %+v %v", updated, err)
	}
}
