package tgmcp

import (
	"context"

	"github.com/alyraffauf/tg/cmd/internal/backend"
)

func pipelineTools() []tool {
	return []tool{
		define("list_pipelines", readOnly, "pipeline list", (*call).listPipelines,
			`Find pipeline IDs for view_pipeline, pipeline_logs, or cancel_pipeline.

Filter by full commit SHAs, remote revisions (HEAD, branches, tags or full
refs), trigger kinds or a result limit. working_directory selects checkout
configuration. For a local Git or jj revision, pass its full commit SHA.`,
			param{"repo", repoTarget},
			param{"commits", optional(arrayOf(commitSHA))},
			param{"revisions", optional(arrayOf(property{"type": "string", "pattern": `\S`}))},
			param{"triggers", optional(arrayOf(triggerKind))},
			param{"limit", optional(resultLimit)},
			param{"working_directory", optional(absolutePath)},
		),
		define("view_pipeline", readOnly, "pipeline view", (*call).viewPipeline,
			`Get a pipeline and its workflow results.`,
			param{"repo", repoTarget},
			param{"pipeline_id", nonempty},
		),
		define("pipeline_status", readOnly, "pipeline status", (*call).pipelineStatus,
			`Get a branch's latest pipeline (defaults to the repository's default branch). Failed workflows are included.`,
			param{"repo", repoTarget},
			param{"branch", optional(property{"type": "string", "pattern": `\S`})},
		),
		define("pipeline_statuses", readOnly, "pipeline status", (*call).pipelineStatuses,
			`Batch-query the latest CI pipeline status for one or more commits.`,
			param{"repo", repoTarget},
			param{"commits", oneOrMore(commitSHA)},
		),
		checked("spindle_info", readOnly, "pipeline spindle", (*call).spindleInfo, checkSpindle,
			`Describe a repository's CI spindle (or an explicit spindle host/DID) and probe its health.`,
			param{"repo", optional(repoTarget)},
			param{"host", optional(nonempty)},
		),
		checked("trigger_pipeline", write, "pipeline trigger", (*call).triggerPipeline, checkTrigger,
			`Start CI for a commit, branch, or jj bookmark/revset. Non-SHA revisions need a local checkout.

Pass ref (such as main or refs/tags/v1) to attach an explicit branch or tag
ref. Pass inputs as repeatable {key, value} entries exposed to workflows as
TANGLED_INPUT_<KEY>.`,
			param{"repo", repoTarget},
			param{"revision", nonempty},
			param{"ref", optional(property{"type": "string", "description": "Explicit branch or tag ref the commit came from, such as main or refs/tags/v1", "minLength": 1})},
			param{"workflows", optional(arrayOf(nonempty))},
			param{"inputs", optional(arrayOf(workflowInput))},
			param{"working_directory", optional(absolutePath)},
		),
		define("cancel_pipeline", write, "pipeline cancel", (*call).cancelPipeline,
			`Cancel blocked, pending or running workflows. Omit workflows to cancel all.`,
			param{"repo", repoTarget},
			param{"pipeline_id", nonempty},
			param{"workflows", optional(arrayOf(nonempty))},
		),
		define("pipeline_logs", readOnly, "pipeline logs", (*call).pipelineLogs,
			`Read pipeline logs within time and output limits.

Omit pipeline_id for the latest pipeline. stopReason explains why collection ended.
Earlier events remain available if the stream fails. The server timeout also applies.
A limit or timeout can leave logs incomplete. Filter workflows to narrow the output.`,
			param{"repo", repoTarget},
			param{"pipeline_id", optional(nonempty)},
			param{"workflows", optional(arrayOf(nonempty))},
			param{"max_events", withDefault(positiveInt(10000), 500)},
			param{"max_bytes", withDefault(positiveInt(1048576), 262144)},
			param{"timeout_seconds", withDefault(property{"type": "number", "exclusiveMinimum": 0, "maximum": 60}, 10)},
		),
		define("approve_pipeline", write, "pipeline approve", (*call).approvePipeline,
			`Allow blocked workflows to run. Review the pipeline's source first.`,
			param{"repo", repoTarget},
			param{"pipeline_id", nonempty},
		),
		checked("retry_pipeline", write, "pipeline retry", (*call).retryPipeline, checkRetry,
			`Rerun a pipeline's stored specification, optionally selecting workflows.

Set failed=true to rerun only workflows that failed, timed out, or were
cancelled. failed cannot be combined with workflows. A blocked pipeline
must be approved before it can be retried.`,
			param{"repo", repoTarget},
			param{"pipeline_id", nonempty},
			param{"workflows", optional(arrayOf(nonempty))},
			param{"failed", boolean},
		),
		define("list_secrets", readOnly, "secret list", (*call).listSecrets,
			"List CI pipeline secret keys and metadata (values are never returned).\n\nRequires owner or collaborator authentication on the repository. To add a\nsecret without passing its value through the model, ask the user to run\n`tg secret add <key> --repo <repo>` on the host.",
			param{"repo", repoTarget},
		),
		define("delete_secret", destructive, "secret delete", (*call).deleteSecret,
			`Delete a CI pipeline secret from a repository's spindle.`,
			param{"repo", repoTarget},
			param{"key", property{"type": "string", "description": "CI secret environment variable name (1-50 ASCII identifier characters: letters, digits, underscores, starting with a letter or underscore)", "pattern": `^[a-zA-Z_][a-zA-Z0-9_]{0,49}$`}},
		),
	}
}

func (c *call) listPipelines(ctx context.Context) (*pipelineList, error) {
	items, err := c.service.ListPipelines(ctx, c.repo, backend.PipelineListOptions{
		Commits: c.list("commits"), Revisions: c.list("revisions"), Triggers: c.list("triggers"), Limit: c.number("limit"),
	})
	if err != nil {
		return nil, err
	}
	return new(pipelineList(items)), nil
}

func (c *call) viewPipeline(ctx context.Context) (*backend.Pipeline, error) {
	return c.service.ViewPipeline(ctx, c.repo, c.str("pipeline_id"))
}

func (c *call) pipelineStatus(ctx context.Context) (*backend.Pipeline, error) {
	status, err := c.service.PipelineStatus(ctx, c.repo, backend.PipelineStatusOptions{Branch: c.str("branch")})
	if err != nil {
		return nil, err
	}
	return status.Pipeline, nil
}

func (c *call) pipelineStatuses(ctx context.Context) (*backend.PipelineStatusesResult, error) {
	return c.service.PipelineStatuses(ctx, c.repo, c.list("commits"))
}

func (c *call) spindleInfo(ctx context.Context) (*backend.SpindleInfoResult, error) {
	var target *backend.Target
	if c.has("repo") {
		target = &c.repo
	}
	return c.service.SpindleInfo(ctx, target, c.str("host"), backend.SpindleInfoOptions{PublicOnly: true})
}

func (c *call) triggerPipeline(ctx context.Context) (*backend.PipelineTriggerResult, error) {
	opts := backend.PipelineTriggerOptions{Ref: c.str("ref")}
	inputs, _ := c.values["inputs"].([]any)
	for _, val := range inputs {
		item, _ := val.(map[string]any)
		key, _ := item["key"].(string)
		value, _ := item["value"].(string)
		opts.Inputs = append(opts.Inputs, backend.PipelineTriggerInput{Key: key, Value: value})
	}
	return c.service.TriggerPipeline(ctx, c.repo, c.str("revision"), c.list("workflows"), opts)
}

func (c *call) cancelPipeline(ctx context.Context) (*backend.PipelineCancelResult, error) {
	return c.service.CancelPipeline(ctx, c.repo, c.str("pipeline_id"), c.list("workflows"))
}

func (c *call) approvePipeline(ctx context.Context) (*backend.PipelineApproveResult, error) {
	return c.service.ApprovePipeline(ctx, c.repo, c.str("pipeline_id"))
}

func (c *call) retryPipeline(ctx context.Context) (*backend.PipelineRetryResult, error) {
	return c.service.RetryPipeline(ctx, c.repo, c.str("pipeline_id"), c.list("workflows"), backend.PipelineRetryOptions{Failed: c.enabled("failed")})
}

func (c *call) listSecrets(ctx context.Context) (*backend.SecretListResult, error) {
	return c.service.ListSecrets(ctx, c.repo)
}

func (c *call) deleteSecret(ctx context.Context) (*backend.SecretDeleteResult, error) {
	return c.service.DeleteSecret(ctx, c.repo, c.str("key"))
}

func checkSpindle(c *call) error {
	if c.has("host") && c.has("repo") {
		return toolError("Provide only one of repo or host")
	}
	if !c.has("host") && !c.has("repo") {
		return toolError("Provide either repo or host")
	}
	return nil
}

func checkRetry(c *call) error {
	if c.enabled("failed") && len(c.list("workflows")) > 0 {
		return toolError("failed cannot be combined with workflows")
	}
	return nil
}

func checkTrigger(c *call) error {
	if _, err := backend.NormalizeExplicitPipelineRef(c.str("ref")); err != nil {
		return toolErrorf("Invalid ref %s", quoteValue(c.str("ref")))
	}
	if !c.has("working_directory") && !backend.IsFullCommitSHA(c.str("revision")) {
		return toolError("Provide an absolute working_directory containing a checkout to resolve the revision, or pass a full 40- or 64-character commit SHA")
	}
	return nil
}
