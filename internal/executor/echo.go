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
//   - "/image cat"    → returns a small PNG file named cat.png as an artifact.
//   - "/ask 질문"     → asks the caller "질문" (input-required) and replies with the answer.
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

		text := strings.TrimSpace(TextOf(ec.Message))
		if ec.StoredTask != nil && ec.StoredTask.Status.State == a2a.TaskStateInputRequired {
			e.finish(ec, fmt.Sprintf("[%s] 답: %s", e.Name, text), yield)
			return
		}
		if q, ok := strings.CutPrefix(text, "/ask "); ok {
			msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(q))
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateInputRequired, msg), nil)
			return
		}
		if name, ok := strings.CutPrefix(text, "/image "); ok {
			part := a2a.NewRawPart(TinyPNG)
			part.Filename, part.MediaType = strings.TrimSpace(name)+".png", "image/png"
			art := a2a.NewArtifactEvent(ec, part)
			art.Artifact.Name = "image"
			art.LastChunk = true
			if !yield(art, nil) {
				return
			}
			done := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(fmt.Sprintf("[%s] %s.png를 그렸습니다", e.Name, strings.TrimSpace(name))))
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, done), nil)
			return
		}

		reply, err := e.respond(ctx, ec)
		if err != nil {
			msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(err.Error()))
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateFailed, msg), nil)
			return
		}

		e.finish(ec, reply, yield)
	}
}

func (e *Echo) finish(ec *a2asrv.ExecutorContext, reply string, yield func(a2a.Event, error) bool) {
	art := a2a.NewArtifactEvent(ec, a2a.NewTextPart(reply))
	art.Artifact.Name = "reply"
	art.LastChunk = true
	if !yield(art, nil) {
		return
	}
	done := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(reply))
	yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, done), nil)
}

// TinyPNG is a 1x1 PNG image, what an echo agent "draws".
var TinyPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0xf8, 0xcf, 0xc0, 0xf0,
	0x1f, 0x00, 0x05, 0x00, 0x01, 0xff, 0x89, 0x99, 0x3d, 0x1d, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45,
	0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
}

func (e *Echo) respond(ctx context.Context, ec *a2asrv.ExecutorContext) (string, error) {
	text := strings.TrimSpace(TextOf(ec.Message))
	if e.Caller == nil {
		return fmt.Sprintf("[%s] %s", e.Name, text), nil
	}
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
