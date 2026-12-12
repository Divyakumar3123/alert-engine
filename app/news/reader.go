package news

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/market/twelvedata"
)

// Provider reads one symbol's press releases per call.
type Provider interface {
	Object(ctx context.Context, endpoint string, query url.Values) (map[string]any, error)
}

// Keep just the fields used by the engine. Release bodies can be large.
type release struct {
	id, title string
	at        time.Time
}

func read(ctx context.Context, provider Provider, symbol string) ([]release, error) {
	query := url.Values{"symbol": {symbol}, "outputsize": {"10"}}
	reply, err := provider.Object(ctx, "press_releases", query)
	if errors.Is(err, twelvedata.ErrNoData) {
		return []release{}, nil
	}
	if err != nil {
		return nil, err
	}
	rows, ok := reply["press_releases"].([]any)
	if !ok {
		return nil, errors.New("expected a list of press releases")
	}
	list := make([]release, len(rows))
	for i, row := range rows {
		fields, _ := row.(map[string]any)
		id, _ := fields["id"].(string)
		title, ok := fields["title"].(string)
		stamp, _ := fields["datetime"].(string)
		at, err := time.Parse(time.RFC3339, stamp)
		if id == "" || !ok || err != nil {
			// A partial first list could make an old release fire on the next read.
			return nil, fmt.Errorf("invalid press release at index %d", i)
		}
		list[i] = release{id: id, title: title, at: at.UTC()}
	}
	slices.Reverse(list) // the provider gives the newest first
	return list, nil
}
