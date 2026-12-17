package forge

import (
	"context"
	"fmt"
)

type giteaComment struct {
	ID               int64     `json:"id"`
	Body             string    `json:"body"`
	User             giteaUser `json:"user"`
	CreatedAt        string    `json:"created_at"`
	Path             string    `json:"path"`
	Position         int       `json:"position"`
	OriginalPosition int       `json:"original_position"`
	// Resolver is who resolved the line's discussion, nil while it is open.
	Resolver *giteaUser `json:"resolver"`
}

// A server may cap pages below the requested limit. Some endpoints also
// ignore pagination and return the entire list on every request.
func (g *gitea) comments(ctx context.Context, path string) ([]giteaComment, error) {
	var all []giteaComment
	seen := make(map[int64]bool)
	for page := 1; ; page++ {
		var batch []giteaComment
		if err := g.get(ctx, fmt.Sprintf("%s?limit=50&page=%d", path, page), &batch); err != nil {
			return nil, err
		}
		before := len(all)
		for _, c := range batch {
			if !seen[c.ID] {
				all = append(all, c)
				seen[c.ID] = true
			}
		}
		if len(all) == before {
			return all, nil
		}
	}
}
