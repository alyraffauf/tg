package gitutil

import (
	"context"
	"fmt"
	"net/url"
	"os"
)

// CloneRepoParams groups the inputs to CloneRepo.
type CloneRepoParams struct {
	KnotHost  string // Knot hosting the repository
	SSHPort   int    // Knot SSH port
	Protocol  string // SSH or HTTPS
	Handle    string // Tangled owner handle
	Repo      string // repository name
	RepoDID   string // stable repository DID, when available
	RepoDir   string // local directory to clone into
	Direct    bool   // bypass tangled.org proxy even on the default Knot (required for private repos)
	AuthToken string // ephemeral Bearer token for HTTPS clone; never persisted
}

func httpsBearerEnv(host, token string) []string {
	key := fmt.Sprintf("http.https://%s/.extraHeader", host)
	return appendGitConfigEnv(os.Environ(), key, "Authorization: Bearer "+token)
}

// CloneRepo clones the repository identified by params into params.RepoDir.
func (c *Client) CloneRepo(ctx context.Context, params CloneRepoParams) error {
	remoteURL, err := cloneRemoteURL(params)
	if err != nil {
		return err
	}
	if params.AuthToken != "" && params.Protocol == "https" {
		parsed, err := url.Parse(remoteURL)
		if err != nil || parsed.Host == "" {
			return fmt.Errorf("parse HTTPS clone URL %q: %w", remoteURL, err)
		}
		return c.runWithEnv(ctx, httpsBearerEnv(parsed.Host, params.AuthToken), "git", "clone", "--", remoteURL, params.RepoDir)
	}
	return c.run(ctx, "git", "clone", "--", remoteURL, params.RepoDir)
}

func CloneRepo(ctx context.Context, params CloneRepoParams) error {
	return defaultClient.CloneRepo(ctx, params)
}

func cloneRemoteURL(params CloneRepoParams) (string, error) {
	if params.RepoDID != "" {
		return repositoryDIDRemoteURL(repositoryDIDRemote{
			Protocol: params.Protocol,
			KnotHost: params.KnotHost,
			SSHPort:  params.SSHPort,
			RepoDID:  params.RepoDID,
			Direct:   params.Direct,
		})
	}
	switch params.Protocol {
	case "ssh":
		return knotRemoteURL(params.KnotHost, params.SSHPort, params.Handle+"/"+params.Repo, params.Direct), nil
	case "https":
		if params.KnotHost == "" {
			return "", fmt.Errorf("HTTPS clone requires a Knot host")
		}
		return "https://" + params.KnotHost + "/" + params.Handle + "/" + params.Repo + ".git", nil
	default:
		return "", fmt.Errorf("unsupported clone protocol %q", params.Protocol)
	}
}
