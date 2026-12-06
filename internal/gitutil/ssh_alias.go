package gitutil

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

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
