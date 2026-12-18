package lark

import (
	"context"
	"errors"
	"testing"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

type deferredMessageSubmitter struct {
	ctx  context.Context
	task func(context.Context) error
}

func (s *deferredMessageSubmitter) Submit(ctx context.Context, _ string, task func(context.Context) error) error {
	s.ctx, s.task = ctx, task
	return nil
}

func TestMessageProcessorResolvesForwardOnlyInsideQueuedTask(t *testing.T) {
	event := newMessageEvent("om_forward")
	event.Event.Message.MessageType = new("merge_forward")
	event.Event.Message.Content = new(`{"content":"Merged and Forwarded Message"}`)
	resolved := *event
	resolved.Event = &larkim.P2MessageReceiveV1Data{Sender: event.Event.Sender, Message: &larkim.EventMessage{MessageType: new("merge_forward"), Content: new(`{"forwarded_text":"quoted child"}`)}}
	executor := &deferredMessageSubmitter{}
	resolverCalls, processorCalls := 0, 0
	handler := NewHandlerSet(HandlerSetOptions{
		MessageExecutor: executor,
		ForwardedResolver: func(_ context.Context, got *larkim.P2MessageReceiveV1) (*larkim.P2MessageReceiveV1, error) {
			resolverCalls++
			if got != event {
				t.Fatal("resolver received another event")
			}
			return &resolved, nil
		},
		MessageProcessor: &messageTestRunner{runFn: func(_ context.Context, got *larkim.P2MessageReceiveV1) {
			processorCalls++
			if got != &resolved {
				t.Fatal("processor did not receive resolved outer event")
			}
		}},
	})
	if err := handler.MessageV2Handler(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	if resolverCalls != 0 || processorCalls != 0 || executor.task == nil {
		t.Fatalf("enqueue did work inline: resolver=%d processor=%d queued=%v", resolverCalls, processorCalls, executor.task != nil)
	}
	if err := executor.task(executor.ctx); err != nil {
		t.Fatal(err)
	}
	if resolverCalls != 1 || processorCalls != 1 {
		t.Fatalf("task calls: resolver=%d processor=%d, want 1 each", resolverCalls, processorCalls)
	}
}

func TestMessageProcessorRejectsEmptyForwardResolution(t *testing.T) {
	event := newMessageEvent("om_forward")
	event.Event.Message.MessageType = new("merge_forward")
	handler := NewHandlerSet(HandlerSetOptions{
		MessageExecutor: immediateSubmitter{},
		ForwardedResolver: func(context.Context, *larkim.P2MessageReceiveV1) (*larkim.P2MessageReceiveV1, error) {
			return nil, nil
		},
		MessageProcessor: &messageTestRunner{runFn: func(context.Context, *larkim.P2MessageReceiveV1) {
			t.Fatal("empty forward lookup reached the processor")
		}},
	})
	if err := handler.submitMessageProcessor(context.Background(), "om_forward", event); err == nil {
		t.Fatal("empty forward resolution must fail the task")
	}
}

func TestMessageProcessorOrdinaryEventSkipsForwardedResolver(t *testing.T) {
	event := newMessageEvent("om_text")
	event.Event.Message.MessageType = new("text")
	event.Event.Message.Content = new(`{"text":"authoritative event text"}`)
	processorCalls := 0
	handler := NewHandlerSet(HandlerSetOptions{
		MessageExecutor: immediateSubmitter{},
		ForwardedResolver: func(context.Context, *larkim.P2MessageReceiveV1) (*larkim.P2MessageReceiveV1, error) {
			t.Fatal("ordinary message invoked forwarded lookup")
			return nil, nil
		},
		MessageProcessor: &messageTestRunner{runFn: func(_ context.Context, got *larkim.P2MessageReceiveV1) {
			processorCalls++
			if got != event || *got.Event.Message.Content != `{"text":"authoritative event text"}` {
				t.Fatal("ordinary event was replaced")
			}
		}},
	})
	if err := handler.submitMessageProcessor(context.Background(), "om_text", event); err != nil || processorCalls != 1 {
		t.Fatalf("ordinary processing: err=%v calls=%d", err, processorCalls)
	}
}

func TestMessageProcessorSuppressesProcessingOnForwardLookupFailure(t *testing.T) {
	event := newMessageEvent("om_forward")
	event.Event.Message.MessageType = new("merge_forward")
	wantErr := errors.New("forward unavailable")
	handler := NewHandlerSet(HandlerSetOptions{
		MessageExecutor: immediateSubmitter{},
		ForwardedResolver: func(context.Context, *larkim.P2MessageReceiveV1) (*larkim.P2MessageReceiveV1, error) {
			return nil, wantErr
		},
		MessageProcessor: &messageTestRunner{runFn: func(context.Context, *larkim.P2MessageReceiveV1) {
			t.Fatal("failed forward lookup reached the processor")
		}},
	})
	if err := handler.submitMessageProcessor(context.Background(), "om_forward", event); !errors.Is(err, wantErr) {
		t.Fatalf("task error = %v, want lookup error", err)
	}
}
