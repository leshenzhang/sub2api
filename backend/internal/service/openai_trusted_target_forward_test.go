package service

import (
	"context"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestOpenAITrustedTargetForwardSingleAttempt(t *testing.T) {
	for _, passthrough := range []bool{false, true} {
		for _, scenario := range []struct {
			name     string
			body     string
			status   int
			response string
			compact  bool
		}{
			{name: "rejected_field", body: `{"model":"gpt-5.5","stream":false,"instructions":"test","truncation":"auto","input":"hello"}`, status: 400, response: `{"error":{"code":"unsupported_parameter","message":"Unsupported parameter: 'truncation'.","param":"truncation"}}`},
			{name: "encrypted", body: `{"model":"gpt-5.5","stream":false,"instructions":"test","input":[{"type":"reasoning","encrypted_content":"gAAA","summary":[]}]}`, status: 400, response: `{"error":{"code":"invalid_encrypted_content","message":"The encrypted content could not be verified."}}`},
			{name: "compact", body: `{"model":"gpt-5.5","stream":false,"instructions":"test","input":[{"type":"message","role":"user","content":"hello"},{"type":"compaction_trigger"}]}`, status: 400, response: `{"error":{"code":"context_length_exceeded","message":"context window exceeded"}}`, compact: true},
			{name: "rate_limit", body: `{"model":"gpt-5.5","stream":false,"instructions":"test","input":"hello"}`, status: 429, response: `{"error":{"message":"rate limit"}}`},
		} {
			name := scenario.name
			if passthrough {
				name += "_passthrough"
			} else {
				name += "_normal"
			}
			t.Run(name, func(t *testing.T) {
				body := []byte(scenario.body)
				c := newOpenAIRejectedFieldTestContext(body)
				SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
				if scenario.compact {
					MarkOpenAINativeCompactionV2(c)
				}
				account := newOpenAIOAuthNamespaceTestAccount()
				if passthrough {
					account.Extra = map[string]any{"openai_passthrough": true}
				}
				upstream := &httpUpstreamRecorder{responses: []*http.Response{newOpenAIRejectedFieldTestResponse(scenario.status, scenario.response), newOpenAIRejectedFieldTestResponse(200, `{"output":[],"usage":{"input_tokens":1,"output_tokens":1}}`)}}
				svc := newOpenAIRejectedFieldTestService(upstream)
				svc.cfg.Gateway.OpenAICompactModel = "gpt-5.4"
				ctx := WithOpenAITrustedTargetAccount(context.Background(), account.ID)
				_, err := svc.Forward(ctx, c, account, body)
				require.Error(t, err)
				require.Len(t, upstream.requests, 1)
				req := upstream.requests[0]
				require.Equal(t, http.MethodPost, req.Method)
				require.True(t, HTTPUpstreamRedirectsDisabled(req.Context()))
				require.Nil(t, req.GetBody)
			})
		}
	}
}

func TestOpenAITrustedTargetForwardRejectsWebSocketAndShadow(t *testing.T) {
	body := []byte(`{"model":"gpt-5.5","stream":false,"input":"hello"}`)
	upstream := &httpUpstreamRecorder{}
	svc := newOpenAIRejectedFieldTestService(upstream)
	svc.cfg = &config.Config{}
	account := newOpenAIOAuthNamespaceTestAccount()
	ctx := WithOpenAITrustedTargetAccount(context.Background(), account.ID)
	c := newOpenAIRejectedFieldTestContext(body)
	SetOpenAIClientTransport(c, OpenAIClientTransportWS)
	_, err := svc.Forward(ctx, c, account, body)
	require.Error(t, err)
	SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
	c.Request.URL.Path = "/v1/chat/completions"
	_, err = svc.Forward(ctx, c, account, body)
	require.Error(t, err)
	c.Request.URL.Path = "/v1/responses"
	parent := int64(7)
	account.ParentAccountID = &parent
	_, err = svc.Forward(ctx, c, account, body)
	require.Error(t, err)
	require.Empty(t, upstream.requests)
}
