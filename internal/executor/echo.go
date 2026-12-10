package executor

import (
	"context"
	"fmt"
	"iter"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
)

// Echo is a test agent used to check the hub end to end.
//
//   - "안녕"          → replies "[name] 안녕"
//   - "@other 안녕"   → asks agent "other" through the hub and replies with its answer,
//     so one echo agent can call another (A → hub → B → hub → A).
type Echo struct {
	Name   string
	Caller Caller
}

var _ a2asrv.AgentExecutor = (*Echo)(nil)

// Execute implements a2asrv.AgentExecutor.
func (e *Echo) Execute(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		if ec.StoredTask == nil {
			if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
				return
			}
		}
		if !yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateWorking, nil), nil) {
			return
		}

		reply, err := e.respond(ctx, ec)
		if err != nil {
			msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(err.Error()))
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateFailed, msg), nil)
			return
		}

		art := a2a.NewArtifactEvent(ec, a2a.NewTextPart(reply))
		art.Artifact.Name = "reply"
		art.LastChunk = true
		if !yield(art, nil) {
			return
		}
		done := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(reply))
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, done), nil)
	}
}

func (e *Echo) respond(ctx context.Context, ec *a2asrv.ExecutorContext) (string, error) {
	text := strings.TrimSpace(TextOf(ec.Message))
	target, rest, ok := parseMention(text)
	if !ok {
		return fmt.Sprintf("[%s] %s", e.Name, text), nil
	}
	if target == e.Name {
		return "", fmt.Errorf("자기 자신(%s)에게는 보낼 수 없습니다", e.Name)
	}

	out := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(rest))
	out.SetMeta(MetaHops, Hops(ec.Message)+1)
	out.SetMeta(MetaParentTask, string(ec.TaskID))
	res, err := e.Caller.Send(ctx, e.Name, target, out)
	if err != nil {
		return "", fmt.Errorf("%s에게 보내기 실패: %w", target, err)
	}
	if t, ok := res.(*a2a.Task); ok && t.Status.State != a2a.TaskStateCompleted {
		return "", fmt.Errorf("%s의 작업이 %s 상태로 끝났습니다: %s", target, t.Status.State, ResultText(t))
	}
	return fmt.Sprintf("[%s] %s의 답: %s", e.Name, target, ResultText(res)), nil
}

// Cancel implements a2asrv.AgentExecutor.
func (e *Echo) Cancel(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCanceled, nil), nil)
	}
}

// parseMention splits "@name rest" into ("name", "rest").
func parseMention(text string) (string, string, bool) {
	if !strings.HasPrefix(text, "@") {
		return "", "", false
	}
	name, rest, _ := strings.Cut(text[1:], " ")
	if name == "" {
		return "", "", false
	}
	return name, strings.TrimSpace(rest), true
}
