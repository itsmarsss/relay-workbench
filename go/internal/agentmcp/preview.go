package agentmcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"

	"relay.local/relay/internal/workflow"
)

// Both calls accept the same plan fields. A replacement title, branch or
// commit message must appear in the preview the person reviewed.
func publicationSchema(update, confirm bool) map[string]any {
	fields := with(map[string]any{
		"repositoryId":  str("Configured repository id. Defaults to the task's only repository."),
		"commitMessage": str("Optional commit message for accepted changes."),
		"body":          str("Optional pull request description."),
	}, false)
	if update {
		fields["remoteBranch"] = str("Only for a linked pull request whose branch the person named.")
		fields["updateDescription"] = boolean("Also update the pull request description.")
	} else {
		fields["branch"] = str("Remote branch to publish.")
		fields["title"] = str("Pull request title.")
		fields["base"] = str("Base branch.")
		fields["draft"] = boolean("Open as a draft.")
	}
	if confirm {
		fields["taskRevision"] = str("Exact taskRevision returned by the confirmed preview.")
		fields["previewDigest"] = str("Exact previewDigest returned by the confirmed preview.")
		return schema(fields, "taskId", "taskRevision", "previewDigest")
	}
	return schema(fields, "taskId")
}

func runPublishPreview(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	return readPreview(ctx, s, args, false)
}
func runPushUpdatePreview(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	return readPreview(ctx, s, args, true)
}

func readPreview(ctx context.Context, s *Server, args map[string]any, update bool) (any, string, error) {
	id, err := s.resolve(ctx, text(args["taskId"]))
	if err != nil {
		return nil, "", err
	}
	task, err := s.task(ctx, id)
	if err != nil {
		return nil, "", err
	}
	preview, err := s.publicationPreview(ctx, task, args, update)
	if err != nil {
		return nil, "", err
	}
	if preview["ready"] != true || len(array(preview["blockers"])) > 0 {
		return preview, "Not ready. Review the blockers and preview again.", nil
	}
	plan := object(preview["plan"])
	if update {
		return preview, fmt.Sprintf("Push accepted changes to %s/%s at %s.", text(preview["remote"]), text(plan["remoteBranch"]), short(text(plan["remoteHead"]))), nil
	}
	return preview, fmt.Sprintf("Publishing would push to %s/%s and open “%s” into %s.", text(preview["remote"]), text(plan["branch"]), text(plan["title"]), text(plan["base"])), nil
}

// Recompute the digest over the whole preview when confirming. The task
// revision alone cannot detect a new remote head, different destination,
// changed plan or a different set of commits. No process-local cache is
// needed, even for several clients previewing one task at the same time.
func (s *Server) publicationPreview(ctx context.Context, task, args map[string]any, update bool) (map[string]any, error) {
	id, revision := text(task["id"]), text(task["taskRevision"])
	if !fullTaskID.MatchString(id) || revision == "" || (args["taskRevision"] != nil && args["taskRevision"] != revision) {
		return nil, errors.New("task changed. Preview again and confirm the new result")
	}
	repo, err := repositoryFor(task, text(args["repositoryId"]))
	if err != nil {
		return nil, err
	}
	path := "/publish-preview"
	query := url.Values{"repositoryId": {repo}}
	if update {
		path = "/push-update-preview"
		if branch := text(args["remoteBranch"]); branch != "" {
			query.Set("remoteBranch", branch)
		}
	}
	value, err := s.Client.Call(ctx, "GET", "/api/tasks/"+id+path+"?"+query.Encode(), nil, nil)
	if err != nil {
		return nil, err
	}
	preview := object(value)
	plan := object(preview["plan"])
	if plan == nil || preview["taskId"] != id || preview["taskRevision"] != revision || object(preview["repository"])["id"] != repo {
		return nil, errors.New("preview does not match the current task and repository. Preview again")
	}
	if update {
		copyKeys(plan, args, "commitMessage", "body", "updateDescription")
	} else {
		copyKeys(plan, args, "branch", "title", "base", "commitMessage", "body", "draft")
	}
	// A blocked preview may be missing a branch or remote head. Return its
	// blockers without issuing a digest that could confirm a later ready plan.
	if preview["ready"] != true || len(array(preview["blockers"])) > 0 {
		return preview, nil
	}
	if update {
		if _, err = workflow.ParsePushUpdatePlan(plan); err != nil {
			return nil, err
		}
		if plan["remoteHead"] != preview["remoteHead"] || plan["remoteBranch"] != preview["remoteBranch"] {
			return nil, errors.New("push plan does not match the previewed branch and head")
		}
	} else if _, err = workflow.ParsePublishPlan(plan); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(preview)
	if err != nil {
		return nil, err
	}
	preview["previewDigest"] = fmt.Sprintf("%x", sha256.Sum256(raw))
	return preview, nil
}

func runPublish(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	return confirmPreview(ctx, s, args, false)
}
func runPushUpdate(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	return confirmPreview(ctx, s, args, true)
}

func confirmPreview(ctx context.Context, s *Server, args map[string]any, update bool) (any, string, error) {
	path, verb := "/publish", "Publishing a pull request for"
	if update {
		path, verb = "/push-update", "Pushing the accepted update of"
	}
	result, err := s.act(ctx, args, "POST", path, func(task map[string]any) (map[string]any, error) {
		preview, err := s.publicationPreview(ctx, task, args, update)
		if err != nil {
			return nil, err
		}
		if blockers := array(preview["blockers"]); len(blockers) > 0 {
			return nil, errors.New(text(blockers[0]))
		}
		if preview["ready"] != true || text(args["previewDigest"]) == "" || preview["previewDigest"] != args["previewDigest"] {
			return nil, errors.New("preview changed. Repeat the reviewed arguments or preview again and ask the person to confirm")
		}
		return map[string]any{"repositoryId": object(preview["repository"])["id"], "confirmed": preview["plan"]}, nil
	})
	if err != nil {
		return nil, "", err
	}
	return brief(result), said(verb, result), nil
}
