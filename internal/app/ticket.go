package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/tangled"
)

func decodeAnyTicket(raw json.RawMessage) (tangled.Ticket, error) {
	var ticket tangled.Ticket
	if err := json.Unmarshal(raw, &ticket); err != nil {
		return tangled.Ticket{}, err
	}
	if ticket.Type != tangled.IssueCollection {
		return tangled.Ticket{}, fmt.Errorf("unexpected ticket type %q", ticket.Type)
	}
	return ticket, nil
}

func decodeTicket(raw json.RawMessage, pull bool) (tangled.Ticket, error) {
	ticket, err := decodeAnyTicket(raw)
	if err != nil {
		return tangled.Ticket{}, err
	}
	if (ticket.TargetBranch != "") != pull {
		return tangled.Ticket{}, errors.New("ticket is not the requested resource kind")
	}
	return ticket, nil
}

func (s *Service) readTicketRecord(ctx context.Context, repo *tangled.Repo, rkey string) (*tangled.ListItem, tangled.Ticket, error) {
	if _, err := syntax.ParseRecordKey(rkey); err != nil {
		return nil, tangled.Ticket{}, err
	}
	uri := "at://" + stringValue(repo.Value.RepoDid) + "/" + tangled.IssueCollection + "/" + rkey
	if s.readVia == "knot" {
		return s.readTicketRecordDirectViaKnot(ctx, repo, uri, rkey)
	}
	item, err := s.appview.GetTicket(ctx, uri)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	if item == nil || item.URI != uri {
		return nil, tangled.Ticket{}, errors.New("appview returned a different ticket URI")
	}
	result := *item
	if s.fosterKnot != "" {
		if err = s.applyFosterTicketOverride(ctx, repo, uri, rkey, &result); err != nil {
			return nil, tangled.Ticket{}, err
		}
	}
	ticket, err := decodeAnyTicket(result.Value)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	result.State = ticket.State
	return &result, ticket, nil
}

func (s *Service) readTicket(ctx context.Context, repo *tangled.Repo, rkey string, pull bool) (*tangled.ListItem, tangled.Ticket, error) {
	item, ticket, err := s.readTicketRecord(ctx, repo, rkey)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	if (ticket.TargetBranch != "") != pull {
		return nil, tangled.Ticket{}, errors.New("ticket is not the requested resource kind")
	}
	return item, ticket, nil
}

func (s *Service) applyFosterTicketOverride(ctx context.Context, repo *tangled.Repo, uri, rkey string, result *tangled.ListItem) error {
	native, err := s.nativeSocial(ctx, repo)
	if err != nil {
		return err
	}
	if native {
		return nil
	}
	found, err := s.knot.NewPublic(s.fosterKnot).GetRecord(ctx, stringValue(repo.Value.RepoDid), tangled.IssueCollection, rkey)
	if err != nil {
		return err
	}
	if found.URI != uri {
		return errors.New("foster returned a different ticket URI")
	}
	result.Value, err = json.Marshal(found.Value)
	if err != nil {
		return err
	}
	// The foster version replaces both the body and its version identifier.
	result.CID = ""
	if found.CID != nil {
		result.CID = found.CID.String()
	}
	return nil
}
