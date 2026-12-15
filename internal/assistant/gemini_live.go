package assistant

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

type geminiTransport struct {
	ws      *websocket.Conn
	writeMu sync.Mutex
}

func dialGemini(ctx context.Context, endpoint, apiKey string) (*geminiTransport, error) {
	dialURL := endpoint
	if u, err := url.Parse(endpoint); err == nil {
		q := u.Query()
		if q.Get("key") == "" && q.Get("access_token") == "" && apiKey != "" {
			q.Set("key", apiKey)
			u.RawQuery = q.Encode()
			dialURL = u.String()
		}
	}

	headers := http.Header{}
	if apiKey != "" {
		headers.Set("x-goog-api-key", apiKey)
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, dialURL, &websocket.DialOptions{
		HTTPHeader: headers,
	})
	if err != nil {
		if resp != nil && resp.Body != nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if text := strings.TrimSpace(string(body)); text != "" {
				return nil, fmt.Errorf("连接 Gemini Live 接口失败（%d）：%s", resp.StatusCode, text)
			}
			return nil, fmt.Errorf("连接 Gemini Live 接口失败（%d）", resp.StatusCode)
		}
		return nil, fmt.Errorf("连接 Gemini Live 接口失败：%w", err)
	}
	ws.SetReadLimit(8 << 20)
	return &geminiTransport{ws: ws}, nil
}

func (g *geminiTransport) sendJSON(ctx context.Context, payload map[string]any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	g.writeMu.Lock()
	defer g.writeMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return g.ws.Write(ctx, websocket.MessageText, data)
}

func (g *geminiTransport) close() {
	_ = g.ws.Close(websocket.StatusNormalClosure, "")
}

func (g *geminiTransport) sendStartGreeting(ctx context.Context, cue string) error {
	return g.sendJSON(ctx, map[string]any{
		"clientContent": map[string]any{
			"turns": []any{
				map[string]any{
					"role":  "user",
					"parts": []any{map[string]any{"text": cue}},
				},
			},
			"turnComplete": true,
		},
	})
}

func (g *geminiTransport) sendAudio(ctx context.Context, pcm []byte) error {
	return g.sendJSON(ctx, map[string]any{
		"realtimeInput": map[string]any{
			"audio": map[string]any{
				"mimeType": "audio/pcm;rate=16000",
				"data":     base64.StdEncoding.EncodeToString(pcm),
			},
		},
	})
}

func (g *geminiTransport) sendWrapUp(ctx context.Context, _, why, owner string) error {
	return g.sendJSON(ctx, map[string]any{
		"clientContent": map[string]any{
			"turns": []any{
				map[string]any{
					"role": "user",
					"parts": []any{
						map[string]any{"text": "（系统提示：" + why + "请在下一句话里客气地告诉对方你会转告" + owner + "，然后道别并调用 end_call。）"},
					},
				},
			},
			"turnComplete": true,
		},
	})
}

func (g *geminiTransport) sendToolResult(ctx context.Context, callID, name, output string) error {
	if name == "" {
		name = "end_call"
	}
	return g.sendJSON(ctx, map[string]any{
		"toolResponse": map[string]any{
			"functionResponses": []any{
				map[string]any{
					"id":   callID,
					"name": name,
					"response": map[string]any{
						"result":  "ok",
						"message": output,
					},
				},
			},
		},
	})
}

func (g *geminiTransport) cancelResponse(context.Context) error { return nil }
func (g *geminiTransport) nudgeResponse(context.Context) error  { return nil }

type geminiServerMessage struct {
	SetupComplete *json.RawMessage `json:"setupComplete"`
	ServerContent *struct {
		Interrupted        bool `json:"interrupted"`
		TurnComplete       bool `json:"turnComplete"`
		GenerationComplete bool `json:"generationComplete"`
		ModelTurn          *struct {
			Parts []struct {
				Text       string `json:"text"`
				InlineData *struct {
					MimeType string `json:"mimeType"`
					Data     string `json:"data"`
				} `json:"inlineData"`
			} `json:"parts"`
		} `json:"modelTurn"`
		InputTranscription *struct {
			Text string `json:"text"`
		} `json:"inputTranscription"`
		OutputTranscription *struct {
			Text string `json:"text"`
		} `json:"outputTranscription"`
	} `json:"serverContent"`
	ToolCall *struct {
		FunctionCalls []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"functionCalls"`
	} `json:"toolCall"`
	UsageMetadata *struct {
		PromptTokenCount   int `json:"promptTokenCount"`
		ResponseTokenCount int `json:"responseTokenCount"`
	} `json:"usageMetadata"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error"`
}

func (g *geminiTransport) events(ctx context.Context) (<-chan serverEvent, <-chan error) {
	out := make(chan serverEvent, 64)
	errc := make(chan error, 1)
	go func() {
		defer close(out)
		emit := func(e serverEvent) bool {
			select {
			case out <- e:
				return true
			case <-ctx.Done():
				return false
			}
		}

		responding := false
		var inBuf strings.Builder
		var audioCarry []byte

		flushInput := func() bool {
			if inBuf.Len() == 0 {
				return true
			}
			text := strings.TrimSpace(inBuf.String())
			inBuf.Reset()
			if text == "" {
				return true
			}
			return emit(serverEvent{
				Type:       "conversation.item.input_audio_transcription.completed",
				Transcript: text,
			})
		}

		ensureResponding := func() bool {
			if responding {
				return true
			}
			if !flushInput() {
				return false
			}
			responding = true
			return emit(serverEvent{Type: "response.created"})
		}

		for {
			_, data, err := g.ws.Read(ctx)
			if err != nil {
				errc <- err
				return
			}
			var msg geminiServerMessage
			if json.Unmarshal(data, &msg) != nil {
				continue
			}

			if msg.Error != nil {
				e := serverEvent{Type: "error"}
				e.Error = &struct {
					Type    string `json:"type"`
					Code    string `json:"code"`
					Message string `json:"message"`
				}{
					Code:    msg.Error.Status,
					Message: msg.Error.Message,
				}
				if !emit(e) {
					return
				}
				continue
			}

			if msg.SetupComplete != nil {
				if !emit(serverEvent{Type: "session.updated"}) {
					return
				}
			}

			if sc := msg.ServerContent; sc != nil {
				if sc.InputTranscription != nil && sc.InputTranscription.Text != "" {
					inBuf.WriteString(sc.InputTranscription.Text)
					if !emit(serverEvent{
						Type: "conversation.item.input_audio_transcription.delta",
						Text: sc.InputTranscription.Text,
					}) {
						return
					}
				}

				if sc.Interrupted {
					audioCarry = nil
					if !flushInput() {
						return
					}
					if !emit(serverEvent{Type: "input_audio_buffer.speech_started"}) {
						return
					}
					if responding {
						responding = false
						if !emit(serverEvent{Type: "response.done"}) {
							return
						}
					}
				}

				if sc.ModelTurn != nil {
					for _, part := range sc.ModelTurn.Parts {
						if part.InlineData != nil && part.InlineData.Data != "" &&
							(part.InlineData.MimeType == "" || strings.HasPrefix(strings.ToLower(part.InlineData.MimeType), "audio/")) {
							if !ensureResponding() {
								return
							}
							rate, bigEndian := parseAudioMimeType(part.InlineData.MimeType)
							pcm, err := base64.StdEncoding.DecodeString(part.InlineData.Data)
							if err != nil {
								continue
							}
							if len(audioCarry) > 0 {
								pcm = append(audioCarry, pcm...)
								audioCarry = nil
							}
							if len(pcm)%2 == 1 {
								audioCarry = []byte{pcm[len(pcm)-1]}
								pcm = pcm[:len(pcm)-1]
							}
							if len(pcm) == 0 {
								continue
							}
							if bigEndian {
								for i := 0; i+1 < len(pcm); i += 2 {
									pcm[i], pcm[i+1] = pcm[i+1], pcm[i]
								}
							}
							if !emit(serverEvent{
								Type:       "response.audio.delta",
								Delta:      base64.StdEncoding.EncodeToString(pcm),
								SampleRate: rate,
								AudioMime:  part.InlineData.MimeType,
							}) {
								return
							}
						}
					}
				}

				if sc.OutputTranscription != nil && sc.OutputTranscription.Text != "" {
					if !ensureResponding() {
						return
					}
					if !emit(serverEvent{
						Type:  "response.audio_transcript.delta",
						Delta: sc.OutputTranscription.Text,
					}) {
						return
					}
				}

				if sc.TurnComplete {
					audioCarry = nil
					if !flushInput() {
						return
					}
					if responding {
						responding = false
						if !emit(serverEvent{Type: "response.audio.done"}) {
							return
						}
						doneEvt := serverEvent{Type: "response.done"}
						if msg.UsageMetadata != nil {
							doneEvt.Response.Usage.InputTokens = msg.UsageMetadata.PromptTokenCount
							doneEvt.Response.Usage.OutputTokens = msg.UsageMetadata.ResponseTokenCount
						}
						if !emit(doneEvt) {
							return
						}
					}
				}
			}

			if msg.ToolCall != nil {
				for _, fc := range msg.ToolCall.FunctionCalls {
					if !emit(serverEvent{
						Type:   "response.function_call_arguments.done",
						Name:   fc.Name,
						CallID: fc.ID,
					}) {
						return
					}
				}
			}
		}
	}()
	return out, errc
}

func parseAudioMimeType(mime string) (rate int, bigEndian bool) {
	rate = 24000
	trimmed := strings.TrimSpace(mime)
	if trimmed == "" {
		return rate, false
	}
	parts := strings.Split(trimmed, ";")
	mediaType := strings.ToLower(strings.TrimSpace(parts[0]))
	if mediaType == "audio/l16" {
		bigEndian = true
	}
	for _, p := range parts[1:] {
		k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.ToLower(strings.TrimSpace(v))
		switch k {
		case "rate":
			if parsed, err := strconv.Atoi(v); err == nil && parsed > 0 {
				rate = parsed
			}
		case "endian", "endianness":
			if v == "little" {
				bigEndian = false
			} else if v == "big" {
				bigEndian = true
			}
		}
	}
	return rate, bigEndian
}

func geminiModelResource(model string) string {
	m := strings.TrimSpace(model)
	if strings.HasPrefix(m, "models/") {
		return m
	}
	return "models/" + m
}

func geminiSetupPayload(cfg Config, prompt string) map[string]any {
	genCfg := map[string]any{
		"responseModalities": []string{"AUDIO"},
	}
	if voice := strings.TrimSpace(cfg.Voice); voice != "" {
		genCfg["speechConfig"] = map[string]any{
			"voiceConfig": map[string]any{
				"prebuiltVoiceConfig": map[string]any{
					"voiceName": voice,
				},
			},
		}
	}
	return map[string]any{
		"setup": map[string]any{
			"model":            geminiModelResource(cfg.Model),
			"generationConfig": genCfg,
			"systemInstruction": map[string]any{
				"parts": []any{map[string]any{"text": prompt}},
			},
			"inputAudioTranscription":  map[string]any{},
			"outputAudioTranscription": map[string]any{},
			"realtimeInputConfig": map[string]any{
				"automaticActivityDetection": map[string]any{
					"disabled":                 false,
					"startOfSpeechSensitivity": "START_SENSITIVITY_HIGH",
					"endOfSpeechSensitivity":   "END_SENSITIVITY_HIGH",
					"prefixPaddingMs":          120,
					"silenceDurationMs":        600,
				},
			},
			"tools": []any{
				map[string]any{
					"functionDeclarations": []any{
						map[string]any{
							"name":        "end_call",
							"description": "道别之后挂断电话。只有在已经和对方道别之后才调用。",
							"parameters": map[string]any{
								"type": "OBJECT",
								"properties": map[string]any{
									"reason": map[string]any{
										"type":        "STRING",
										"description": "结束通话的原因，例如：已问清来意、推销电话、对方挂断",
									},
								},
							},
						},
					},
				},
			},
		},
	}
}

func configureGemini(ctx context.Context, g *geminiTransport, events <-chan serverEvent, cfg Config, prompt string) (audioFormat, error) {
	format := audioFormat{in: 16000, out: 24000}
	if err := g.sendJSON(ctx, geminiSetupPayload(cfg, prompt)); err != nil {
		return format, err
	}
	setupCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err := waitFor(setupCtx, events, "session.updated"); err != nil {
		return format, err
	}
	return format, nil
}
