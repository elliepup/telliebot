package pick

import "context"

// Searcher is a Source that can find titles by name. Results are the best
// matches first, and may leave out the trailer to keep searches to one
// request.
type Searcher interface {
	Search(ctx context.Context, query string) ([]Result, error)
}

// Lookuper is a Source that can fetch one of its titles in full by Result
// ID. It returns ErrNoResults if the title doesn't exist.
type Lookuper interface {
	Lookup(ctx context.Context, id string) (Result, error)
}
