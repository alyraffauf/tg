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

const (
	watchSessionBytes = 16 << 20
	watchSessionTTL   = 7 * 24 * time.Hour
	watchMaxSessions  = 32
)

type watchHistoryScan struct {
	Cursor      string               `json:"cursor"`
	Pages       int                  `json:"pages"`
	SeenCursors []string             `json:"seenCursors"`
	Versions    []knot.RecordVersion `json:"versions"`
	Baseline    bool                 `json:"baseline"`
	Ready       bool                 `json:"ready"`
}

type watchStreamedMutation struct {
	CID     string `json:"cid,omitempty"`
	Deleted bool   `json:"deleted,omitempty"`
}

type watchPendingJetstream struct {
	Operation  string          `json:"operation"`
	CID        string          `json:"cid,omitempty"`
	Record     json.RawMessage `json:"record,omitempty"`
	OccurredAt string          `json:"occurredAt,omitempty"`
	Actor      string          `json:"actor,omitempty"`
}

type watchRecord struct {
	Scan             *watchHistoryScan       `json:"scan,omitempty"`
	Kind             string                  `json:"kind"`
	CID              string                  `json:"cid,omitempty"`
	Value            json.RawMessage         `json:"value"`
	ChangeID         string                  `json:"changeId"`
	HistoryAttempted bool                    `json:"historyAttempted"`
	HistoryReady     bool                    `json:"historyReady"`
	AwaitingHead     bool                    `json:"awaitingHead,omitempty"`
	PendingOverlap   []watchPendingJetstream `json:"pendingOverlap,omitempty"`
	Streamed         []watchStreamedMutation `json:"streamed,omitempty"`
}

type watchRepoMetadata struct {
	Name        *string  `json:"Name"`
	Knot        string   `json:"Knot"`
	RepoDid     *string  `json:"RepoDid"`
	Spindle     *string  `json:"Spindle"`
	Description *string  `json:"Description"`
	Website     *string  `json:"Website"`
	Topics      []string `json:"Topics"`
	CreatedAt   string   `json:"CreatedAt"`
}

func watchRepoMetadataFrom(meta tangled.RepoMetadata) watchRepoMetadata {
	return watchRepoMetadata{
		Name:        meta.Name,
		Knot:        meta.Knot,
		RepoDid:     meta.RepoDid,
		Spindle:     meta.Spindle,
		Description: meta.Description,
		Website:     meta.Website,
		Topics:      meta.Topics,
		CreatedAt:   meta.CreatedAt,
	}
}

func (meta watchRepoMetadata) toRepoMetadata() tangled.RepoMetadata {
	return tangled.RepoMetadata{
		Name:        meta.Name,
		Knot:        meta.Knot,
		RepoDid:     meta.RepoDid,
		Spindle:     meta.Spindle,
		Description: meta.Description,
		Website:     meta.Website,
		Topics:      meta.Topics,
		CreatedAt:   meta.CreatedAt,
	}
}

type watchSession struct {
	Repository            watchRepoMetadata      `json:"repository"`
	Private               bool                   `json:"private,omitempty"`
	ViewerDID             string                 `json:"viewerDid,omitempty"`
	PipelineNext          int                    `json:"pipelineNext"`
	Version               int                    `json:"version"`
	ID                    string                 `json:"id"`
	PR                    string                 `json:"pr"`
	Scope                 string                 `json:"scope"`
	NextPollAt            time.Time              `json:"nextPollAt"`
	CreatedAt             time.Time              `json:"createdAt"`
	HistoryNext           int                    `json:"historyNext"`
	CommentCursors        map[string]string      `json:"commentCursors"`
	CommentsNext          int                    `json:"commentsNext"`
	PipelineCursor        string                 `json:"pipelineCursor"`
	JetstreamEndpoint     string                 `json:"jetstreamEndpoint,omitempty"`
	JetstreamCursor       int64                  `json:"jetstreamCursor,omitempty"`
	JetstreamOverlapEndUS int64                  `json:"jetstreamOverlapEndUs,omitempty"`
	Initialized           bool                   `json:"initialized"`
	Records               map[string]watchRecord `json:"records"`
	Pipelines             map[string]Pipeline    `json:"pipelines"`
	Coverage              map[string]string      `json:"coverage"`
	Errors                map[string]string      `json:"errors"`
	Events                []PullWatchEvent       `json:"events"`
}

func watchCursor(id string, sequence int) string {
	return base64.RawURLEncoding.EncodeToString([]byte("1:" + id + ":" + strconv.Itoa(sequence)))
}

func parseWatchCursor(cursor string) (string, int, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", 0, errors.New("cursor_invalid")
	}
	parts := strings.Split(string(raw), ":")
	if len(parts) != 3 || parts[0] != "1" || len(parts[1]) != 32 {
		return "", 0, errors.New("cursor_invalid")
	}
	if _, err = hex.DecodeString(parts[1]); err != nil {
		return "", 0, errors.New("cursor_invalid")
	}
	sequence, err := strconv.Atoi(parts[2])
	if err != nil || sequence < 0 {
		return "", 0, errors.New("cursor_invalid")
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
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, 0, nil, err
	}
	var id string
	var sequence int
	var err error
	if cursor != "" {
		id, sequence, err = parseWatchCursor(cursor)
	} else {
		id, err = createWatchSession(dir, pr, scope)
	}
	if err != nil {
		return nil, 0, nil, err
	}
	return loadLockedWatchSession(dir, id, sequence, pr, scope)
}

func createWatchSession(dir, pr, scope string) (string, error) {
	// Serialize session creation and quota enforcement across CLI/MCP processes.
	lock, err := fsutil.TryLock(filepath.Join(dir, "create.lock"))
	if err != nil {
		return "", err
	}
	defer func() { _ = lock.Close() }()
	if err = cleanupWatchPending(dir); err != nil {
		return "", err
	}
	count, err := pruneExpiredWatchSessions(dir)
	if err != nil {
		return "", err
	}
	if count >= watchMaxSessions {
		return "", fmt.Errorf("capacity_exceeded: at most %d watch sessions retained for seven days", watchMaxSessions)
	}
	var random [16]byte
	if _, err = rand.Read(random[:]); err != nil {
		return "", err
	}
	id := hex.EncodeToString(random[:])
	session := &watchSession{
		Version:   1,
		ID:        id,
		PR:        pr,
		Scope:     scope,
		CreatedAt: time.Now(),
		Records:   map[string]watchRecord{},
		Pipelines: map[string]Pipeline{},
		Coverage:  map[string]string{},
		Errors:    map[string]string{},
		Events:    []PullWatchEvent{},
	}
	if err = saveWatchSession(dir, session); err != nil {
		return "", err
	}
	return id, nil
}

func pruneExpiredWatchSessions(dir string) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		expired, err := isWatchSessionEntryExpired(dir, entry)
		if err != nil {
			return 0, err
		}
		if expired {
			removed, err := tryRemoveExpiredWatchSession(dir, entry.Name())
			if err != nil {
				return 0, err
			}
			if removed {
				continue
			}
		}
		count++
	}
	return count, nil
}

func isWatchSessionEntryExpired(dir string, entry os.DirEntry) (bool, error) {
	info, err := entry.Info()
	if err != nil {
		return false, err
	}
	if time.Since(info.ModTime()) > watchSessionTTL {
		return true, nil
	}
	//nolint:gosec // entry.Name() comes from os.ReadDir(dir) inside the watch state directory.
	file, err := os.Open(filepath.Join(dir, entry.Name()))
	if err != nil {
		return false, err
	}
	var metadata struct {
		CreatedAt time.Time `json:"createdAt"`
	}
	err = json.NewDecoder(io.LimitReader(file, watchSessionBytes+1)).Decode(&metadata)
	_ = file.Close()
	if err != nil {
		return false, fmt.Errorf("read watch session %s: %w", entry.Name(), err)
	}
	return time.Since(metadata.CreatedAt) > watchSessionTTL, nil
}

func tryLockWatchFile(path string) (*os.File, bool) {
	lock, err := fsutil.TryLock(path)
	if err != nil {
		return nil, false
	}
	return lock, true
}

func isWatchSessionID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func tryRemoveExpiredWatchSession(dir, name string) (bool, error) {
	base := strings.TrimSuffix(name, ".json")
	expiredLock, locked := tryLockWatchFile(filepath.Join(dir, base+".lock"))
	if !locked {
		return false, nil
	}
	err := os.Remove(filepath.Join(dir, name))
	_ = os.Remove(filepath.Join(dir, base+".pending"))
	_ = expiredLock.Close()
	if err != nil {
		return false, err
	}
	return true, nil
}

func loadLockedWatchSession(dir, id string, sequence int, pr, scope string) (*watchSession, int, *os.File, error) {
	lock, err := fsutil.TryLock(filepath.Join(dir, id+".lock"))
	if err != nil {
		return nil, 0, nil, err
	}
	fail := func(err error) (*watchSession, int, *os.File, error) {
		_ = lock.Close()
		return nil, 0, nil, err
	}
	//nolint:gosec // id is a validated 32-char hex watch session ID inside the watch state directory.
	file, err := os.Open(filepath.Join(dir, id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return fail(errors.New("cursor_expired"))
	}
	if err != nil {
		return fail(err)
	}
	defer func() { _ = file.Close() }()
	var session watchSession
	if err = json.NewDecoder(io.LimitReader(file, watchSessionBytes+1)).Decode(&session); err != nil {
		return fail(err)
	}
	if err = validateWatchSession(&session, id, sequence, pr, scope); err != nil {
		return fail(err)
	}
	return &session, sequence, lock, nil
}

func validateWatchSession(session *watchSession, id string, sequence int, pr, scope string) error {
	if session.Version != 1 || session.ID != id || (pr != "" && session.PR != pr) || session.Scope != scope {
		return errors.New("cursor_mismatch")
	}
	if time.Since(session.CreatedAt) > watchSessionTTL {
		return errors.New("cursor_expired")
	}
	if !validWatchSessionState(session) {
		return errors.New("invalid watch session state")
	}
	if sequence > len(session.Events) {
		return errors.New("cursor_invalid")
	}
	return nil
}

func validWatchSessionState(session *watchSession) bool {
	if session.Records == nil || session.Pipelines == nil || session.Coverage == nil || session.Errors == nil {
		return false
	}
	return session.HistoryNext >= 0 && session.CommentsNext >= 0 && session.PipelineNext >= 0 && session.JetstreamCursor >= 0 && session.JetstreamOverlapEndUS >= 0
}

func saveWatchSession(dir string, session *watchSession) error {
	raw, err := json.Marshal(session)
	if err != nil {
		return err
	}
	if len(raw) > watchSessionBytes {
		return errors.New("capacity_exceeded: watch session exceeds 16 MiB; start a new session")
	}
	// A session lock (or the creation lock for a fresh ID) owns this path.
	// A crash leaves at most one recoverable staging file for the session.
	//nolint:gosec // session.ID is an internal hex session identifier inside the watch state directory.
	file, err := os.OpenFile(filepath.Join(dir, session.ID+".pending"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	if err = file.Chmod(0o600); err != nil {
		_ = file.Close()
		return err
	}
	if _, err = file.Write(raw); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = os.Rename(file.Name(), filepath.Join(dir, session.ID+".json")); err != nil {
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
		if err = cleanupWatchEntry(dir, entry); err != nil {
			return err
		}
	}
	return nil
}

func cleanupWatchEntry(dir string, entry os.DirEntry) error {
	if strings.HasPrefix(entry.Name(), ".watch-") {
		return cleanupLegacyWatchFile(dir, entry)
	}
	if !strings.HasSuffix(entry.Name(), ".pending") {
		return nil
	}
	id := strings.TrimSuffix(entry.Name(), ".pending")
	if !isWatchSessionID(id) {
		return nil
	}
	lock, locked := tryLockWatchFile(filepath.Join(dir, id+".lock"))
	if !locked {
		return nil
	}
	err := os.Remove(filepath.Join(dir, entry.Name()))
	_ = lock.Close()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func cleanupLegacyWatchFile(dir string, entry os.DirEntry) error {
	info, err := entry.Info()
	if err != nil {
		return err
	}
	if time.Since(info.ModTime()) <= watchSessionTTL {
		return nil
	}
	if err = os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
