package app

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/alyraffauf/tg/internal/fsutil"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

const watchSessionBytes = 16 << 20
const watchSessionTTL = 7 * 24 * time.Hour
const watchMaxSessions = 32

type watchHistoryScan struct {
	Cursor      string               `json:"cursor"`
	Pages       int                  `json:"pages"`
	SeenCursors []string             `json:"seenCursors"`
	Versions    []knot.RecordVersion `json:"versions"`
	Baseline    bool                 `json:"baseline"`
	Ready       bool                 `json:"ready"`
}

type watchRecord struct {
	Scan             *watchHistoryScan `json:"scan,omitempty"`
	Kind             string            `json:"kind"`
	Value            json.RawMessage   `json:"value"`
	ChangeID         string            `json:"changeId"`
	HistoryAttempted bool              `json:"historyAttempted"`
	HistoryReady     bool              `json:"historyReady"`
}

type watchSession struct {
	Repository     tangled.RepoMetadata   `json:"repository"`
	Private        bool                   `json:"private,omitempty"`
	ViewerDID      string                 `json:"viewerDid,omitempty"`
	PipelineNext   int                    `json:"pipelineNext"`
	Version        int                    `json:"version"`
	ID             string                 `json:"id"`
	PR             string                 `json:"pr"`
	Scope          string                 `json:"scope"`
	NextPollAt     time.Time              `json:"nextPollAt"`
	CreatedAt      time.Time              `json:"createdAt"`
	HistoryNext    int                    `json:"historyNext"`
	CommentCursors map[string]string      `json:"commentCursors"`
	CommentsNext   int                    `json:"commentsNext"`
	PipelineCursor string                 `json:"pipelineCursor"`
	Initialized    bool                   `json:"initialized"`
	Records        map[string]watchRecord `json:"records"`
	Pipelines      map[string]Pipeline    `json:"pipelines"`
	Coverage       map[string]string      `json:"coverage"`
	Errors         map[string]string      `json:"errors"`
	Events         []PullWatchEvent       `json:"events"`
}

func watchCursor(id string, sequence int) string {
	return base64.RawURLEncoding.EncodeToString([]byte("1:" + id + ":" + strconv.Itoa(sequence)))
}

func parseWatchCursor(cursor string) (string, int, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", 0, fmt.Errorf("cursor_invalid")
	}
	parts := strings.Split(string(raw), ":")
	if len(parts) != 3 || parts[0] != "1" || len(parts[1]) != 32 {
		return "", 0, fmt.Errorf("cursor_invalid")
	}
	if _, err := hex.DecodeString(parts[1]); err != nil {
		return "", 0, fmt.Errorf("cursor_invalid")
	}
	sequence, err := strconv.Atoi(parts[2])
	if err != nil || sequence < 0 {
		return "", 0, fmt.Errorf("cursor_invalid")
	}
	return parts[1], sequence, nil
}

func (s *Service) watchDir() (string, error) {
	if s.watchDirectory != "" {
		return s.watchDirectory, nil
	}
	root := os.Getenv("XDG_STATE_HOME")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(root, "tg", "pr-watch"), nil
}

func openWatchSession(dir, cursor, pr, scope string) (*watchSession, int, *os.File, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, 0, nil, err
	}
	var id string
	var sequence int
	var err error
	if cursor != "" {
		id, sequence, err = parseWatchCursor(cursor)
		if err != nil {
			return nil, 0, nil, err
		}
	} else {
		// Serialize session creation and quota enforcement across CLI/MCP processes.
		lock, err := fsutil.TryLock(filepath.Join(dir, "create.lock"))
		if err != nil {
			return nil, 0, nil, err
		}
		defer lock.Close()
		if err := cleanupWatchPending(dir); err != nil {
			return nil, 0, nil, err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, 0, nil, err
		}
		count := 0
		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				return nil, 0, nil, err
			}
			expired := time.Since(info.ModTime()) > watchSessionTTL
			if !expired {
				file, err := os.Open(filepath.Join(dir, entry.Name()))
				if err != nil {
					return nil, 0, nil, err
				}
				var metadata struct{ CreatedAt time.Time }
				err = json.NewDecoder(io.LimitReader(file, watchSessionBytes+1)).Decode(&metadata)
				file.Close()
				if err != nil {
					return nil, 0, nil, fmt.Errorf("read watch session %s: %w", entry.Name(), err)
				}
				expired = time.Since(metadata.CreatedAt) > watchSessionTTL
			}
			if expired {
				expiredLock, err := fsutil.TryLock(filepath.Join(dir, strings.TrimSuffix(entry.Name(), ".json")+".lock"))
				if err == nil {
					err = os.Remove(filepath.Join(dir, entry.Name()))
					_ = os.Remove(filepath.Join(dir, strings.TrimSuffix(entry.Name(), ".json")+".pending"))
					expiredLock.Close()
					if err != nil {
						return nil, 0, nil, err
					}
					continue
				}
			}

			count++
		}
		if count >= watchMaxSessions {
			return nil, 0, nil, fmt.Errorf("capacity_exceeded: at most %d watch sessions retained for seven days", watchMaxSessions)
		}
		var random [16]byte
		if _, err := rand.Read(random[:]); err != nil {
			return nil, 0, nil, err
		}
		id = hex.EncodeToString(random[:])
		session := &watchSession{Version: 1, ID: id, PR: pr, Scope: scope, CreatedAt: time.Now(), Records: map[string]watchRecord{}, Pipelines: map[string]Pipeline{}, Coverage: map[string]string{}, Errors: map[string]string{}, Events: []PullWatchEvent{}}
		if err := saveWatchSession(dir, session); err != nil {
			return nil, 0, nil, err
		}
	}
	lock, err := fsutil.TryLock(filepath.Join(dir, id+".lock"))
	if err != nil {
		return nil, 0, nil, err
	}
	fail := func(err error) (*watchSession, int, *os.File, error) { lock.Close(); return nil, 0, nil, err }
	file, err := os.Open(filepath.Join(dir, id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return fail(fmt.Errorf("cursor_expired"))
	}
	if err != nil {
		return fail(err)
	}
	defer file.Close()
	var session watchSession
	if err := json.NewDecoder(io.LimitReader(file, watchSessionBytes+1)).Decode(&session); err != nil {
		return fail(err)
	}
	if session.Version != 1 || session.ID != id || (pr != "" && session.PR != pr) || session.Scope != scope {
		return fail(fmt.Errorf("cursor_mismatch"))
	}
	if time.Since(session.CreatedAt) > watchSessionTTL {
		return fail(fmt.Errorf("cursor_expired"))
	}
	if session.Records == nil || session.Pipelines == nil || session.Coverage == nil || session.Errors == nil || session.HistoryNext < 0 || session.CommentsNext < 0 || session.PipelineNext < 0 {
		return fail(fmt.Errorf("invalid watch session state"))
	}
	if sequence > len(session.Events) {
		return fail(fmt.Errorf("cursor_invalid"))
	}
	return &session, sequence, lock, nil
}

func saveWatchSession(dir string, session *watchSession) error {
	raw, err := json.Marshal(session)
	if err != nil {
		return err
	}
	if len(raw) > watchSessionBytes {
		return fmt.Errorf("capacity_exceeded: watch session exceeds 16 MiB; start a new session")
	}
	// A session lock (or the creation lock for a fresh ID) owns this path.
	// A crash leaves at most one recoverable staging file for the session.
	file, err := os.OpenFile(filepath.Join(dir, session.ID+".pending"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := file.Chmod(0600); err != nil {
		file.Close()
		return err
	}
	if _, err := file.Write(raw); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), filepath.Join(dir, session.ID+".json")); err != nil {
		return err
	}
	return fsutil.SyncDir(dir)
}

// The creation lock serializes cleanup with new sessions. Resumed writers hold
// their session lock, so their staging files cannot be removed while in use.
func cleanupWatchPending(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".watch-") {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if time.Since(info.ModTime()) > watchSessionTTL {
				if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}
			continue
		}
		if !strings.HasSuffix(entry.Name(), ".pending") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".pending")
		if len(id) != 32 {
			continue
		}
		if _, err := hex.DecodeString(id); err != nil {
			continue
		}
		lock, err := fsutil.TryLock(filepath.Join(dir, id+".lock"))
		if err != nil {
			continue
		}
		err = os.Remove(filepath.Join(dir, entry.Name()))
		lock.Close()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
