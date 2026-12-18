package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

type recordingPipelineLogsService struct {
	target       app.Target
	pipeline     string
	workflows    []string
	checkStatus  bool
	statusResult *app.PipelineStatusResult
	statusErr    error
	events       []app.PipelineLogEvent
	logsResult   app.PipelineLogsResult
	err          error
}

func (service *recordingPipelineLogsService) TargetFromCWD(context.Context) (app.Target, error) {
	return app.Target{}, errors.New("unexpected target detection")
}

func (service *recordingPipelineLogsService) PipelineStatus(context.Context, app.Target, ...app.PipelineStatusOptions) (*app.PipelineStatusResult, error) {
	if service.statusResult != nil || service.statusErr != nil {
		return service.statusResult, service.statusErr
	}
	return nil, errors.New("unexpected pipeline status lookup")
}

func (service *recordingPipelineLogsService) PipelineLogs(_ context.Context, target app.Target, pipeline string, workflows []string, callback func(app.PipelineLogEvent) error, opts ...app.PipelineLogsOptions) (app.PipelineLogsResult, error) {
	service.target = target
	service.pipeline = pipeline
	service.workflows = append([]string(nil), workflows...)
	if len(opts) > 0 {
		service.checkStatus = opts[0].CheckStatus
	}
	for _, event := range service.events {
		if err := callback(event); err != nil {
			return app.PipelineLogsResult{}, err
		}
	}
	return service.logsResult, service.err
}

func TestPipelineLogsJSONStreamsNDJSONToStdout(t *testing.T) {
	service := &recordingPipelineLogsService{events: []app.PipelineLogEvent{
		{Type: "data", Data: &app.PipelineLogData{Stream: "stdout", Content: "out", Workflow: "build"}},
		{Type: "data", Data: &app.PipelineLogData{Stream: "stderr", Content: "err", Workflow: "build"}},
	}}
	command := newPipelineLogsCommand(service)
	command.Flags().Bool("json", false, "")
	command.SetArgs([]string{"pipeline-1", "--repo", "owner.test/example", "--workflow", "build", "--json"})
	var stdout, stderr bytes.Buffer
	command.SetOut(&stdout)
	command.SetErr(&stderr)
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"content":"out"`) || !strings.Contains(lines[1], `"content":"err"`) {
		t.Fatalf("NDJSON output = %q", stdout.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q", stderr.String())
	}
	if service.target.String() != "owner.test/example" || service.pipeline != "pipeline-1" || len(service.workflows) != 1 || service.workflows[0] != "build" {
		t.Fatalf("service input: target=%s pipeline=%q workflows=%q", service.target, service.pipeline, service.workflows)
	}
}

func TestPipelineLogsJSONPropagatesStreamAndWriterErrors(t *testing.T) {
	streamFailure := errors.New("stream failed")
	service := &recordingPipelineLogsService{err: streamFailure}
	command := newPipelineLogsCommand(service)
	command.Flags().Bool("json", false, "")
	command.SetArgs([]string{"pipeline-1", "--repo", "owner.test/example", "--json"})
	command.SetOut(&bytes.Buffer{})
	if err := command.Execute(); !errors.Is(err, streamFailure) {
		t.Fatalf("stream error = %v", err)
	}

	service.err = nil
	service.events = []app.PipelineLogEvent{{Type: "data", Data: &app.PipelineLogData{Content: "line"}}}
	command = newPipelineLogsCommand(service)
	command.Flags().Bool("json", false, "")
	command.SetArgs([]string{"pipeline-1", "--repo", "owner.test/example", "--json"})
	command.SetOut(errorWriter{})
	if err := command.Execute(); !errors.Is(err, errWrite) {
		t.Fatalf("writer error = %v", err)
	}
}

func TestPipelineLogEventStreamColorPolicyIndependent(t *testing.T) {
	var stdout, stderr bytes.Buffer
	outEvent := app.PipelineLogEvent{
		Data: &app.PipelineLogData{Workflow: "build", Stream: "stdout", Content: "ok\n"},
	}
	errEvent := app.PipelineLogEvent{
		Data: &app.PipelineLogData{Workflow: "build", Stream: "stderr", Content: "warn\n"},
	}
	if err := renderPipelineLogEventStreams(&stdout, &stderr, outEvent, true, false); err != nil {
		t.Fatal(err)
	}
	if err := renderPipelineLogEventStreams(&stdout, &stderr, errEvent, true, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "\x1b[") {
		t.Fatalf("stdout should be colored when stdoutColor=true: %q", stdout.String())
	}
	if strings.Contains(stderr.String(), "\x1b[") {
		t.Fatalf("redirected stderr should not contain ANSI escapes: %q", stderr.String())
	}
}

func TestPipelineLogsExitStatus(t *testing.T) {
	for _, tc := range []struct {
		name            string
		args            []string
		logsResult      app.PipelineLogsResult
		streamErr       error
		wantCheckStatus bool
		wantPipeline    string
		wantErr         error
	}{
		{
			name:            "without flag exits zero even when logsResult is not succeeded",
			args:            []string{"pipeline-1", "--repo", "owner.test/example", "--json"},
			logsResult:      app.PipelineLogsResult{Succeeded: false},
			wantCheckStatus: false,
			wantPipeline:    "pipeline-1",
			wantErr:         nil,
		},
		{
			name:            "with flag exits zero when succeeded",
			args:            []string{"pipeline-1", "--repo", "owner.test/example", "--exit-status", "--json"},
			logsResult:      app.PipelineLogsResult{Succeeded: true},
			wantCheckStatus: true,
			wantPipeline:    "pipeline-1",
			wantErr:         nil,
		},
		{
			name:            "with flag returns errPipelineFailed after streaming logs when unsuccessful",
			args:            []string{"pipeline-1", "--repo", "owner.test/example", "--workflow", "lint.yml", "--exit-status", "--json"},
			logsResult:      app.PipelineLogsResult{Succeeded: false},
			wantCheckStatus: true,
			wantPipeline:    "pipeline-1",
			wantErr:         errPipelineFailed,
		},
		{
			name:            "with flag and omitted pipeline ID checks latest pipeline",
			args:            []string{"--repo", "owner.test/example", "--exit-status"},
			logsResult:      app.PipelineLogsResult{Succeeded: false},
			wantCheckStatus: true,
			wantPipeline:    "latest-1",
			wantErr:         errPipelineFailed,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := &recordingPipelineLogsService{
				statusResult: &app.PipelineStatusResult{Pipeline: &app.Pipeline{ID: "latest-1"}},
				events:       []app.PipelineLogEvent{{Type: "data", Data: &app.PipelineLogData{Stream: "stdout", Content: "log line\n", Workflow: "lint.yml"}}},
				logsResult:   tc.logsResult,
				err:          tc.streamErr,
			}
			command := newPipelineLogsCommand(service)
			command.SilenceErrors = true
			command.SilenceUsage = true
			command.Flags().Bool("json", false, "")
			command.Flags().Bool("markdown", false, "")
			command.SetArgs(tc.args)
			var stdout, stderr bytes.Buffer
			command.SetOut(&stdout)
			command.SetErr(&stderr)

			err := command.Execute()
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Execute() error = %v, want %v", err, tc.wantErr)
			}
			if service.checkStatus != tc.wantCheckStatus || service.pipeline != tc.wantPipeline {
				t.Fatalf("checkStatus=%t pipeline=%q, want checkStatus=%t pipeline=%q", service.checkStatus, service.pipeline, tc.wantCheckStatus, tc.wantPipeline)
			}
			if !strings.Contains(stdout.String(), "log line") {
				t.Fatalf("stdout missing streamed logs: %q", stdout.String())
			}
			if stderr.Len() != 0 {
				t.Fatalf("unexpected stderr = %q", stderr.String())
			}
		})
	}
}
