package app

import (
	"context"
	"errors"
	"strings"

	"github.com/alyraffauf/tg/tangled"
)

// CreateIssueInput configures issue creation with optional labels, media attachments, and assignees.
type CreateIssueInput struct {
	Target      Target
	Title       string
	Body        string
	ImageDir    string
	Attachments []string
	Labels      []string
	Assignees   []string
}

func (s *Service) CreateIssue(ctx context.Context, t Target, title, body string, imageDirs ...string) (*CreatedRecordResult, error) {
	imageDir := ""
	if len(imageDirs) > 0 {
		imageDir = imageDirs[0]
	}
	return s.CreateIssueWithInput(ctx, CreateIssueInput{
		Target:   t,
		Title:    title,
		Body:     body,
		ImageDir: imageDir,
	})
}

// CreateIssueWithInput creates an issue with optional media attachments and assignees.
func (s *Service) CreateIssueWithInput(ctx context.Context, in CreateIssueInput) (*CreatedRecordResult, error) {
	if strings.TrimSpace(in.Title) == "" {
		return nil, errors.New("title must not be empty")
	}
	assignees, err := s.resolveAssignees(ctx, in.Assignees)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveRepo(ctx, in.Target)
	if err != nil {
		return nil, err
	}
	labelTokens, err := s.resolveCreateTicketLabels(ctx, stringValue(repo.Value.RepoDid), in.Labels)
	if err != nil {
		return nil, err
	}
	record := ticketRecord(in.Title, in.Body, "")
	record.TangledLabels = labelTokens
	record.Assignees = assignees
	record.Body, err = s.uploadMarkdownMedia(ctx, repo, record.Body, markdownMediaOptions{
		ImageDir:    in.ImageDir,
		Attachments: in.Attachments,
		AutoImages:  true,
	})
	if err != nil {
		return nil, err
	}
	receipt, warnings, err := s.socialProcedure(ctx, repo, "com.atproto.repo.createRecord", map[string]any{"collection": tangled.IssueCollection, "record": record})
	if err != nil {
		return nil, err
	}
	return &CreatedRecordResult{URI: receipt.URI, CID: receipt.CID, Rkey: extractRKey(receipt.URI), Warnings: warnings}, nil
}
