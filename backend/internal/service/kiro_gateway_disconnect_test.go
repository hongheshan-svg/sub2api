//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// kiroBlockingUpstream 可先吐出一部分帧，再阻塞到放行或请求被取消。
type kiroBlockingUpstream struct {
	srv      *httptest.Server
	calls    atomic.Int32
	received chan struct{}
	release  chan struct{}
	canceled chan struct{}
}

func newKiroBlockingUpstream(t *testing.T, status int, first, rest []byte) *kiroBlockingUpstream {
	t.Helper()
	u := &kiroBlockingUpstream{
		received: make(chan struct{}),
		release:  make(chan struct{}),
		canceled: make(chan struct{}),
	}
	var receivedOnce, canceledOnce sync.Once
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.calls.Add(1)
		// 读完请求体，服务端才会监听连接断开并取消 r.Context()。
		_, _ = io.Copy(io.Discard, r.Body)
		if len(first) > 0 {
			w.WriteHeader(status)
			_, _ = w.Write(first)
			_ = http.NewResponseController(w).Flush()
		}
		receivedOnce.Do(func() { close(u.received) })
		select {
		case <-u.release:
			if len(first) == 0 {
				w.WriteHeader(status)
			}
			_, _ = w.Write(rest)
		case <-r.Context().Done():
			canceledOnce.Do(func() { close(u.canceled) })
		}
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func startKiroForward(ctx context.Context, u *kiroBlockingUpstream, stream bool) <-chan forwardOutcome {
	gin.SetMode(gin.TestMode)
	body := `{"model":"claude-sonnet-4-5-20250929","max_tokens":100,"messages":[{"role":"user","content":"hi"}],"stream":false}`
	if stream {
		body = strings.Replace(body, `"stream":false`, `"stream":true`, 1)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body)).WithContext(ctx)
	svc := &KiroGatewayService{callEndpointOverride: kiroTestOverrideCallingServer(u.srv)}
	done := make(chan forwardOutcome, 1)
	go func() {
		result, err := svc.ForwardUpstream(ctx, c, kiroTestOAuthAccount(500), []byte(body))
		done <- forwardOutcome{result: result, err: err}
	}()
	return done
}

func requireKiroUpstreamAlive(t *testing.T, u *kiroBlockingUpstream, done <-chan forwardOutcome) {
	t.Helper()
	select {
	case <-u.canceled:
		t.Fatal("upstream request was cancelled after the client disconnected")
	case out := <-done:
		t.Fatalf("Forward returned before upstream finished: result=%v err=%v", out.result, out.err)
	case <-time.After(300 * time.Millisecond):
	}
}

// 客户端断开后仍要拿到末尾 meteringEvent 的真实用量——无论断在响应头之前还是响应体中途。
func TestKiroNonStreamDisconnect_WaitsForUpstreamUsage(t *testing.T) {
	head := kiroTestEventFrame("assistantResponseEvent", `{"content":"Hello"}`)
	tail := kiroTestConcatFrames(
		kiroTestEventFrame("metadataEvent", `{"stopReason":"end_turn"}`),
		kiroTestEventFrame("meteringEvent", `{"unit":"credit","usage":1,"cacheReadInputTokens":12,"cacheCreationInputTokens":3}`),
	)
	for name, frames := range map[string][2][]byte{
		"before headers": {nil, kiroTestConcatFrames(head, tail)},
		"mid body":       {head, tail},
	} {
		t.Run(name, func(t *testing.T) {
			u := newKiroBlockingUpstream(t, http.StatusOK, frames[0], frames[1])
			clientCtx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ctx, drain := WithNonStreamDisconnectDrain(clientCtx, 5*time.Second)
			defer drain.Stop()

			done := startKiroForward(ctx, u, false)
			waitClosed(t, u.received, "upstream request")
			cancel()
			requireKiroUpstreamAlive(t, u, done)
			close(u.release)

			out := waitOutcome(t, done)
			require.NoError(t, out.err)
			require.NotNil(t, out.result)
			require.Equal(t, 12, out.result.Usage.CacheReadInputTokens)
			require.Equal(t, 3, out.result.Usage.CacheCreationInputTokens)
			require.Positive(t, out.result.Usage.OutputTokens)
			require.EqualValues(t, 1, u.calls.Load())
		})
	}
}

// Kiro 不走公用 HTTPUpstream，等待上限必须由它自己执行；超时后也不能再换端点重发。
func TestKiroNonStreamDisconnect_TimeoutCancelsUpstreamWithoutRetry(t *testing.T) {
	u := newKiroBlockingUpstream(t, http.StatusOK, nil, nil)
	clientCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	const timeout = 400 * time.Millisecond
	ctx, drain := WithNonStreamDisconnectDrain(clientCtx, timeout)
	defer drain.Stop()

	done := startKiroForward(ctx, u, false)
	waitClosed(t, u.received, "upstream request")
	start := time.Now()
	cancel()
	waitClosed(t, u.canceled, "upstream cancellation after drain timeout")
	require.GreaterOrEqual(t, time.Since(start), timeout)

	out := waitOutcome(t, done)
	require.Error(t, out.err)
	require.Nil(t, out.result)
	require.EqualValues(t, 1, u.calls.Load())
}

// 断开后上游返回 429：正常情况会换下一个端点，没有客户端时不再重发。
func TestKiroNonStreamDisconnect_UpstreamErrorDoesNotTryNextEndpoint(t *testing.T) {
	u := newKiroBlockingUpstream(t, http.StatusTooManyRequests, nil, []byte(`{"message":"Too many requests"}`))
	clientCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx, drain := WithNonStreamDisconnectDrain(clientCtx, 5*time.Second)
	defer drain.Stop()

	done := startKiroForward(ctx, u, false)
	waitClosed(t, u.received, "upstream request")
	cancel()
	requireKiroUpstreamAlive(t, u, done)
	close(u.release)

	out := waitOutcome(t, done)
	require.ErrorContains(t, out.err, "client disconnected")
	require.Nil(t, out.result)
	require.EqualValues(t, 1, u.calls.Load())
}

// 未开启（配置为 0）或流式请求：保持原行为，客户端断开即取消上游。
func TestKiroDisconnect_CancelsUpstreamWhenNotDraining(t *testing.T) {
	for name, stream := range map[string]bool{"disabled": false, "stream": true} {
		t.Run(name, func(t *testing.T) {
			u := newKiroBlockingUpstream(t, http.StatusOK, nil, nil)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if stream {
				var drain *NonStreamDisconnectDrain
				ctx, drain = WithNonStreamDisconnectDrain(ctx, 5*time.Second)
				defer drain.Stop()
			}
			done := startKiroForward(ctx, u, stream)
			waitClosed(t, u.received, "upstream request")
			cancel()
			waitClosed(t, u.canceled, "upstream cancellation")
			require.Error(t, waitOutcome(t, done).err)
		})
	}
}
