package githistory

import "context"

// LoadDepth loads the page opts asks for and, on a first page, keeps reading
// until at least depth commits are in: a refresh then shows as much as the
// list it replaces.
func LoadDepth(ctx context.Context, dir string, opts HistoryOptions, depth int) (*HistoryResult, error) {
	if depth > clampLimit(opts.Limit) {
		opts.Limit = min(depth, MaxLimit)
	}
	res, err := LoadHistory(ctx, dir, opts)
	if err != nil || res.HistoryChanged {
		return res, err
	}
	for res.HasMore && len(res.Items) < depth {
		opts.Skip, opts.HistoryToken = opts.Skip+res.Limit, res.HistoryToken
		page, err := LoadHistory(ctx, dir, opts)
		if err != nil {
			return nil, err
		}
		if page.HistoryChanged {
			return page, nil
		}
		res.Items = append(res.Items, page.Items...)
		res.HasMore = page.HasMore
		if len(page.Items) == 0 {
			break
		}
	}
	return res, nil
}
