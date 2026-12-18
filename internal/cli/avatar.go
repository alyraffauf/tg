package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
)

type avatarFetcher interface {
	ActorAvatars(context.Context, []string) map[string][]byte
}

type avatarSet struct {
	ids   map[string]uint32
	pngs  map[string][]byte
	order []string
}

func loadAvatarsForWriter(ctx context.Context, fetcher avatarFetcher, writer io.Writer, dids []string) *avatarSet {
	if fetcher == nil || len(dids) == 0 {
		return nil
	}
	if !detectTerminalCaps(writer).graphicsEnabled {
		return nil
	}
	loaded := fetcher.ActorAvatars(ctx, dids)
	if len(loaded) == 0 {
		return nil
	}
	order := make([]string, 0, len(loaded))
	for did, png := range loaded {
		if len(png) > 0 {
			order = append(order, did)
		}
	}
	if len(order) == 0 {
		return nil
	}
	slices.Sort(order)
	ids := make(map[string]uint32, len(order))
	for _, did := range order {
		ids[did] = kittyImageID(did)
	}
	return &avatarSet{ids: ids, pngs: loaded, order: order}
}

func (a *avatarSet) transmit(writer io.Writer) {
	if a == nil {
		return
	}
	for _, did := range a.order {
		_, _ = fmt.Fprint(writer, kittyTransmit(a.ids[did], a.pngs[did]))
	}
}

func (a *avatarSet) has(did string) bool {
	if a == nil {
		return false
	}
	_, ok := a.ids[did]
	return ok
}

func (a *avatarSet) placeholder(did string) string {
	if a == nil {
		return ""
	}
	id, ok := a.ids[did]
	if !ok {
		return ""
	}
	return kittyPlaceholder(id)
}

func (a *avatarSet) prefix(did, styled string) string {
	ph := a.placeholder(did)
	if ph == "" {
		return styled
	}
	if styled == "" {
		return ph
	}
	return ph + " " + styled
}
