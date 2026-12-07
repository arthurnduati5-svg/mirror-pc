package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const chatSystem = mcpInstructions + `
You talk to the user in a terminal. Be concise. Keep working until the task is done.`

type chatMsg map[string]any

func httpJSON(method, url, key string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := (&http.Client{Timeout: 5 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s: %s", resp.Status, truncate(string(b), 300))
	}
	return json.Unmarshal(b, out)
}

// chatTurn lets an OpenAI-compatible model (DeepSeek, OpenAI, Gemini compat, Ollama…) use Mirror's tools.
func chatTurn(base, key, model, local string, tools []map[string]any, msgs *[]chatMsg, user string, out io.Writer) error {
	*msgs = append(*msgs, chatMsg{"role": "user", "content": user})
	for round := 0; round < 40; round++ {
		var resp struct {
			Choices []struct {
				Message struct {
					Content   string `json:"content"`
					Reasoning string `json:"reasoning_content"`
					ToolCalls []struct {
						ID       string                           `json:"id"`
						Type     string                           `json:"type"`
						Function struct{ Name, Arguments string } `json:"function"`
					} `json:"tool_calls"`
				} `json:"message"`
			} `json:"choices"`
		}
		err := httpJSON("POST", strings.TrimRight(base, "/")+"/chat/completions", key,
			map[string]any{"model": model, "messages": *msgs, "tools": tools, "tool_choice": "auto"}, &resp)
		if err != nil {
			return err
		}
		if len(resp.Choices) == 0 {
			return fmt.Errorf("the model returned no answer")
		}
		m := resp.Choices[0].Message
		am := chatMsg{"role": "assistant", "content": m.Content}
		if m.Reasoning != "" {
			am["reasoning_content"] = m.Reasoning
		}
		if len(m.ToolCalls) == 0 {
			*msgs = append(*msgs, am)
			fmt.Fprintln(out, m.Content)
			return nil
		}
		var calls []map[string]any
		for _, tc := range m.ToolCalls {
			calls = append(calls, map[string]any{"id": tc.ID, "type": "function", "function": map[string]any{"name": tc.Function.Name, "arguments": tc.Function.Arguments}})
		}
		am["tool_calls"] = calls
		*msgs = append(*msgs, am)
		if strings.TrimSpace(m.Content) != "" {
			fmt.Fprintln(out, m.Content)
		}
		for _, tc := range m.ToolCalls {
			var args map[string]any
			_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
			fmt.Fprintf(out, "  → %s %s\n", tc.Function.Name, truncate(tc.Function.Arguments, 100))
			var res map[string]any
			content := ""
			if err := httpJSON("POST", local+"/api/"+tc.Function.Name, "", args, &res); err != nil {
				content = "error: " + err.Error()
			} else {
				b, _ := json.Marshal(res)
				content = string(b)
			}
			*msgs = append(*msgs, chatMsg{"role": "tool", "tool_call_id": tc.ID, "content": content})
		}
	}
	return fmt.Errorf("stopped after 40 tool rounds")
}

func cmdChat(args []string) {
	fs := flag.NewFlagSet("chat", flag.ExitOnError)
	base := fs.String("base", envOr("MIRROR_CHAT_BASE", "https://api.deepseek.com"), "OpenAI-compatible API base URL")
	model := fs.String("model", envOr("MIRROR_MODEL", "deepseek-chat"), "model name")
	once := fs.String("once", "", "run one prompt and exit")
	fs.Parse(args)
	key := ""
	for _, k := range []string{"MIRROR_API_KEY", "DEEPSEEK_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY"} {
		if v := os.Getenv(k); v != "" {
			key = v
			break
		}
	}
	if key == "" {
		fmt.Fprintln(os.Stderr, "Set your API key first, e.g. in PowerShell:  $env:DEEPSEEK_API_KEY='sk-...'")
		os.Exit(1)
	}
	c, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Run `mirror init` first.")
		os.Exit(1)
	}
	local := "http://" + c.APIAddr + "/s/" + c.Token
	var tools []map[string]any
	if err := httpJSON("GET", local+"/tools", "", nil, &tools); err != nil {
		fmt.Fprintln(os.Stderr, "Mirror is not running. Start it with the Start Mirror shortcut (or `mirrord`).", err)
		os.Exit(1)
	}
	msgs := []chatMsg{{"role": "system", "content": chatSystem}}
	if *once != "" {
		if err := chatTurn(*base, key, *model, local, tools, &msgs, *once, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}
	fmt.Printf("Mirror chat with %s @ %s. Type /exit to quit.\n", *model, *base)
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for {
		fmt.Print("\nyou> ")
		if !sc.Scan() {
			return
		}
		line := strings.TrimSpace(sc.Text())
		if line == "/exit" {
			return
		}
		if line == "" {
			continue
		}
		if err := chatTurn(*base, key, *model, local, tools, &msgs, line, os.Stdout); err != nil {
			fmt.Println("error:", err)
		}
	}
}
