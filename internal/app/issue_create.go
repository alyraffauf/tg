package app

import (
	"context"
	"errors"
	"strings"

	"github.com/alyraffauf/tg/tangled"
)

func (s *Service) CreateIssue(ctx context.Context, t Target, title, body string, imageDirs ...string) (*CreatedRecordResult, error) {
	if strings.TrimSpace(title) == "" {
		return nil, errors.New("title must not be empty")
	}
	repo, err := s.resolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	imageDir := ""
	if len(imageDirs) > 0 {
		imageDir = imageDirs[0]
	}
	record := ticketRecord(title, body, "")
	record.Body, err = s.uploadMarkdownImages(ctx, repo, record.Body, imageDir)
	if err != nil {
		return nil, err
	}
	receipt, warnings, err := s.socialProcedure(ctx, repo, "com.atproto.repo.createRecord", map[string]any{"collection": tangled.IssueCollection, "record": record})
	if err != nil {
		return nil, err
	}
	return &CreatedRecordResult{URI: receipt.URI, CID: receipt.CID, Rkey: extractRKey(receipt.URI), Warnings: warnings}, nil
}
