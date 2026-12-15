package assistant

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

type realtimeTransport interface {
	events(ctx context.Context) (<-chan serverEvent, <-chan error)
	sendStartGreeting(ctx context.Context, cue string) error
	sendAudio(ctx context.Context, pcm []byte) error
	sendWrapUp(ctx context.Context, prompt, why, owner string) error
	sendToolResult(ctx context.Context, callID, name, output string) error
	cancelResponse(ctx context.Context) error
	nudgeResponse(ctx context.Context) error
	close()
}

// conn is a Qwen-Omni-Realtime WebSocket session.
type conn struct {
	ws      *websocket.Conn
	writeMu sync.Mutex
	seq     atomic.Int64
}

func dial(ctx context.Context, endpoint, apiKey string) (*conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + apiKey}},
	})
	if err != nil {
		if resp != nil && resp.Body != nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if text := strings.TrimSpace(string(body)); text != "" {
				return nil, fmt.Errorf("连接实时语音接口失败（%d）：%s", resp.StatusCode, text)
			}
			return nil, fmt.Errorf("连接实时语音接口失败（%d）", resp.StatusCode)
		}
		return nil, fmt.Errorf("连接实时语音接口失败：%w", err)
	}
	ws.SetReadLimit(8 << 20)
	return &conn{ws: ws}, nil
}

func (c *conn) send(ctx context.Context, event map[string]any) error {
	event["event_id"] = fmt.Sprintf("event_vocat_%d_%d", time.Now().UnixMilli(), c.seq.Add(1))
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return c.ws.Write(ctx, websocket.MessageText, data)
}

func (c *conn) close() { _ = c.ws.Close(websocket.StatusNormalClosure, "") }

func (c *conn) sendStartGreeting(ctx context.Context, cue string) error {
	if err := c.send(ctx, map[string]any{"type": "conversation.item.create", "item": map[string]any{
		"type": "message", "role": "user",
		"content": []any{map[string]any{"type": "input_text", "text": cue}},
	}}); err != nil {
		return err
	}
	return c.send(ctx, map[string]any{"type": "response.create"})
}

func (c *conn) sendAudio(ctx context.Context, pcm []byte) error {
	return c.send(ctx, map[string]any{
		"type":  "input_audio_buffer.append",
		"audio": base64.StdEncoding.EncodeToString(pcm),
	})
}

func (c *conn) sendWrapUp(ctx context.Context, prompt, why, owner string) error {
	return c.send(ctx, map[string]any{"type": "session.update", "session": map[string]any{
		"instructions": prompt + "\n" + why + "请在下一句话里客气地告诉对方你会转告" + owner + "，然后道别并调用 end_call。",
	}})
}

func (c *conn) sendToolResult(ctx context.Context, callID, _, output string) error {
	return c.send(ctx, map[string]any{"type": "conversation.item.create", "item": map[string]any{
		"type": "function_call_output", "call_id": callID, "output": output,
	}})
}

func (c *conn) cancelResponse(ctx context.Context) error {
	return c.send(ctx, map[string]any{"type": "response.cancel"})
}

func (c *conn) nudgeResponse(ctx context.Context) error {
	return c.send(ctx, map[string]any{"type": "response.create"})
}

// serverEvent holds the fields used from every server event type.
type serverEvent struct {
	Type       string `json:"type"`
	Delta      string `json:"delta"`
	Text       string `json:"text"`
	Stash      string `json:"stash"`
	Transcript string `json:"transcript"`
	Name       string `json:"name"`
	CallID     string `json:"call_id"`
	SampleRate int    `json:"-"`
	AudioMime  string `json:"-"`
	Error      *struct {
		Type    string `json:"type"`
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Session struct {
		Audio struct {
			Input struct {
				Format struct {
					SampleRate int `json:"sample_rate"`
				} `json:"format"`
			} `json:"input"`
			Output struct {
				Format struct {
					SampleRate int `json:"sample_rate"`
				} `json:"format"`
			} `json:"output"`
		} `json:"audio"`
	} `json:"session"`
	Response struct {
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	} `json:"response"`
}

func (e serverEvent) errorText() string {
	if e.Error == nil {
		return "未知错误"
	}
	if e.Error.Code != "" {
		return e.Error.Code + "：" + e.Error.Message
	}
	return e.Error.Message
}

// events reads server events until the connection closes.
func (c *conn) events(ctx context.Context) (<-chan serverEvent, <-chan error) {
	out := make(chan serverEvent, 64)
	errc := make(chan error, 1)
	go func() {
		defer close(out)
		for {
			_, data, err := c.ws.Read(ctx)
			if err != nil {
				errc <- err
				return
			}
			var e serverEvent
			if json.Unmarshal(data, &e) != nil {
				continue
			}
			select {
			case out <- e:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, errc
}

var errServerGone = errors.New("实时语音接口断开了连接")

func waitFor(ctx context.Context, events <-chan serverEvent, kind string) (serverEvent, error) {
	for {
		select {
		case <-ctx.Done():
			return serverEvent{}, errors.New("实时语音接口没有响应")
		case e, ok := <-events:
			if !ok {
				return e, errServerGone
			}
			if e.Type == "error" {
				return e, errors.New("实时语音接口报错：" + e.errorText())
			}
			if e.Type == kind {
				return e, nil
			}
		}
	}
}
