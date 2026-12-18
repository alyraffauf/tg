package gitutil

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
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
			return "", errors.New("HTTPS clone requires a Knot host")
		}
		return "https://" + params.KnotHost + "/" + params.Handle + "/" + params.Repo + ".git", nil
	default:
		return "", fmt.Errorf("unsupported clone protocol %q", params.Protocol)
	}
}

type PushNewRepoParams struct {
	Dir        string // local repository to push from
	KnotHost   string // explicit Knot hosting the repository
	SSHPort    int    // Knot SSH port
	RepoDID    string // stable repository DID, when available
	RemoteName string // git remote to add and push to
	Direct     bool   // bypass tangled.org proxy even on the default Knot (required for private repos)
}

// PushNewRepo adds a remote at Dir and pushes the current branch.
// Fails if RemoteName already exists.
func (c *Client) PushNewRepo(ctx context.Context, params PushNewRepoParams) error {
	if params.RemoteName == "" || strings.HasPrefix(params.RemoteName, "-") || strings.ContainsAny(params.RemoteName, "\x00\r\n") {
		return fmt.Errorf("invalid remote name %q", params.RemoteName)
	}
	remoteURL, err := repositoryDIDRemoteURL(repositoryDIDRemote{
		Protocol: "ssh",
		KnotHost: params.KnotHost,
		SSHPort:  params.SSHPort,
		RepoDID:  params.RepoDID,
		Direct:   params.Direct,
	})
	if err != nil {
		return err
	}
	if err := c.runGitIn(ctx, params.Dir, "remote", "add", params.RemoteName, remoteURL); err != nil {
		return fmt.Errorf("add remote %q (already exists? use --remote to pick another name): %w", params.RemoteName, err)
	}
	if err := c.runGitIn(ctx, params.Dir, "push", "-u", params.RemoteName, "HEAD"); err != nil {
		pushErr := fmt.Errorf("push to %q: %w", params.RemoteName, err)
		if rollbackErr := c.runGitIn(context.WithoutCancel(ctx), params.Dir, "remote", "remove", params.RemoteName); rollbackErr != nil {
			return fmt.Errorf("%w; remove added remote: %w", pushErr, rollbackErr)
		}
		return pushErr
	}
	return nil
}

type sshDestination struct {
	host, user, port string
}

// OpenSSH configuration can interpolate these values into Match exec commands.
var sshAliasPart = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9._-]*$`)

type sshAliases map[sshDestination]string

func (aliases sshAliases) hostname(ctx context.Context, u *url.URL) string {
	dest := sshDestination{host: u.Hostname(), user: u.User.Username(), port: u.Port()}
	if host, ok := aliases[dest]; ok {
		return host
	}
	if !sshAliasPart.MatchString(dest.host) || (dest.user != "" && !sshAliasPart.MatchString(dest.user)) {
		return dest.host
	}
	args := []string{"-G"}
	if dest.user != "" {
		args = append(args, "-l", dest.user)
	}
	if dest.port != "" {
		args = append(args, "-p", dest.port)
	}
	args = append(args, "--", dest.host)
	host := dest.host
	// Configuration can run helpers during Match evaluation. Bound the lookup
	// and keep relative helper paths outside the repository being inspected.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.Dir = filepath.VolumeName(os.TempDir()) + string(os.PathSeparator)
	cmd.WaitDelay = 100 * time.Millisecond
	if output, err := cmd.Output(); err == nil {
		for line := range strings.SplitSeq(string(output), "\n") {
			if value, ok := strings.CutPrefix(line, "hostname "); ok && value != "" {
				host = value
				break
			}
		}
	}
	aliases[dest] = host
	return host
}
