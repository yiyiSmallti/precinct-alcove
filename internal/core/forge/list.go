package forge

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

type change struct {
	// Commits
	SHA, ID, Hash, CommitID, Title, Message, Comment string
	Commit                                           struct{ Message string }
	// Files
	Filename, Status, Patch, Diff, ChangeType string
	NewPath                                   string `json:"new_path"`
	OldPath                                   string `json:"old_path"`
	New, Old                                  struct{ Path string }
	Item                                      struct{ Path, ObjectID, OriginalObjectID string }
	Additions, Deletions                      int
	Added                                     int `json:"lines_added"`
	Removed                                   int `json:"lines_removed"`
}

func (c *client) list(ctx context.Context, q Request) (Result, error) {
	var out Result
	path := c.pull(q.PR.Number)
	index := max(0, q.Page)
	pageArg := "&page=" + strconv.Itoa(index+1)
	skipArg := "&$skip=" + strconv.Itoa(index*100)
	files := q.Action == "files"
	route := "/" + q.Action
	var changes []change
	switch c.Provider {
	case "bitbucket":
		if files {
			route = "/diffstat"
		}
		var page struct {
			Values []change
			Next   string
		}
		if e := c.get(ctx, path+route+"?pagelen=100"+pageArg, &page); e != nil {
			return out, e
		}
		changes = page.Values
		out.More = page.Next != ""
	case "azure":
		if files {
			var iterations struct{ Value []struct{ ID int } }
			if e := c.get(ctx, path+"/iterations", &iterations); e != nil {
				return out, e
			}
			last := 0
			for _, it := range iterations.Value {
				last = max(last, it.ID)
			}
			if last == 0 {
				return out, fmt.Errorf("找不到请求的迭代记录")
			}
			var page struct {
				ChangeEntries []change
				NextSkip      int
			}
			if e := c.get(ctx, fmt.Sprintf("%s/iterations/%d/changes?$top=100", path, last)+skipArg, &page); e != nil {
				return out, e
			}
			changes = page.ChangeEntries
			out.More = page.NextSkip > 0
		} else {
			var page struct{ Value []change }
			if e := c.get(ctx, path+route+"?$top=100"+skipArg, &page); e != nil {
				return out, e
			}
			changes = page.Value
		}
	default:
		if files && c.Provider == "gitlab" {
			route = "/diffs"
		}
		size := "?per_page=100"
		if c.Provider == "gitea" {
			size = "?limit=30"
		}
		if e := c.get(ctx, path+route+size+pageArg, &changes); e != nil {
			return out, e
		}
	}
	if len(changes) >= 100 && c.Provider != "bitbucket" || len(changes) >= 30 && c.Provider == "gitea" {
		out.More = true
	}
	// Gitea and Bitbucket list the files without their diffs, and give the
	// whole diff apart.
	var patches map[string]string
	if files && len(changes) > 0 && (c.Provider == Gitea || c.Provider == "bitbucket") {
		diff, whole := "", path+"/diff"
		if c.Provider == Gitea {
			whole = path + ".diff"
		}
		if e := c.get(ctx, whole, &diff); e != nil {
			out.Note = "读不到差异：" + e.Error()
		}
		patches = filePatches(diff)
	}
	for _, v := range changes {
		if files {
			name := first(v.Filename, v.NewPath, v.OldPath, v.New.Path, v.Old.Path, v.Item.Path)
			label := strings.TrimSpace(name + "  " + first(v.Status, v.ChangeType))
			if c.Provider != "gitlab" && c.Provider != "azure" {
				label += fmt.Sprintf("  +%d −%d", v.Additions+v.Added, v.Deletions+v.Removed)
			}
			item := Item{Label: label, Path: name, OldPath: first(v.OldPath, v.Old.Path), Detail: first(v.Patch, v.Diff, patches[name])}
			if c.Provider == "azure" {
				item.Old, item.New = v.Item.OriginalObjectID, v.Item.ObjectID
				if strings.Contains(v.ChangeType, "delete") {
					item.Old, item.New = first(item.Old, item.New), ""
				} else if strings.Contains(v.ChangeType, "add") {
					item.Old = ""
				}
			}
			out.Items = append(out.Items, item)
		} else {
			id := first(v.SHA, v.ID, v.Hash, v.CommitID)
			msg := first(v.Commit.Message, v.Message, v.Comment, v.Title)
			line, _, _ := strings.Cut(msg, "\n")
			out.Items = append(out.Items, Item{Label: id[:min(len(id), 10)] + "  " + line, Detail: id + "\n" + msg})
		}
	}
	return out, nil
}
