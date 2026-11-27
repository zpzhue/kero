package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/chzyer/readline"
	"kero/internal/agent"
	"kero/internal/config"
	"kero/internal/modelinfo"
	"kero/internal/session"
	"kero/internal/terminal"
	"kero/internal/tools"
	"kero/internal/tui"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "kero:", err)
		os.Exit(1)
	}
}
func run() error {
	if len(os.Args) > 1 && os.Args[1] == "config" {
		if len(os.Args) > 2 && os.Args[2] == "path" {
			p, e := config.Path()
			if e == nil {
				fmt.Println(p)
			}
			return e
		}
		c, e := config.Load()
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return e
		}
		_, e = config.ConfigureMenu(bufio.NewReader(os.Stdin), c)
		if errors.Is(e, config.ErrCancelled) {
			fmt.Println("已取消配置，未保存更改。")
			return nil
		}
		return e
	}
	fs := flag.NewFlagSet("kero", flag.ContinueOnError)
	resume := fs.String("resume", "", "恢复指定 ID 的会话")
	version := fs.Bool("version", false, "显示版本")
	if e := fs.Parse(os.Args[1:]); e != nil {
		return e
	}
	if *version {
		fmt.Println("kero dev")
		return nil
	}
	stdin := bufio.NewReader(os.Stdin)
	c, e := config.Load()
	if errors.Is(e, os.ErrNotExist) {
		fmt.Println("欢迎使用 Kero，请先完成初始配置。")
		c, e = config.Configure(stdin, config.Config{})
	}
	if e != nil {
		return e
	}
	root, e := os.Getwd()
	if e != nil {
		return e
	}
	root, e = filepath.EvalSymlinks(root)
	if e != nil {
		return e
	}
	s, messages, e := session.Open(*resume, root)
	if e != nil {
		return e
	}
	defer func() { _ = s.Close() }()
	if terminal.Interactive() {
		return tui.Run(tui.Options{
			Config:     &c,
			Session:    s,
			Messages:   messages,
			Root:       root,
			Permission: c.Permission,
		})
	}
	dir, e := os.UserConfigDir()
	if e != nil {
		return e
	}
	if e = os.MkdirAll(filepath.Join(dir, "kero"), 0700); e != nil {
		return e
	}
	input, e := terminal.NewWithReader(filepath.Join(dir, "kero", "history"), stdin)
	if e != nil {
		return e
	}
	defer input.Close()
	fmt.Printf("Kero\n工作区  %s\n会话    %s\n默认模型  %s    权限  %s\n", terminal.Safe(root), s.ID(), terminal.Safe(c.Model), c.Permission)
	if input.Interactive() {
		fmt.Println("Enter 发送 · 行末 \\ 续行 · /help 查看命令")
	}
	fmt.Println()
	if *resume != "" {
		printRecoveredConversation(messages)
	}
	manualProfile := ""
	var lastRequest, lastReason string
	resolver := modelinfo.NewResolver(modelinfo.Options{})
	workspace := new(tools.Workspace)
	for {
		text, err := input.Read()
		if errors.Is(err, io.EOF) {
			fmt.Println("再见。")
			return nil
		}
		if err != nil {
			if errors.Is(err, readline.ErrInterrupt) {
				fmt.Println("已取消输入。")
				continue
			}
			return err
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		command := strings.TrimSpace(text)
		if command == "/exit" {
			fmt.Println("再见。")
			return nil
		}
		if command == "/help" {
			terminal.PrintHelp()
			continue
		}
		if command == "/status" {
			fmt.Printf("会话  %s\n工作区  %s\n权限  %s\n默认模型  %s\n", s.ID(), terminal.Safe(root), c.Permission, terminal.Safe(c.Model))
			if manualProfile != "" {
				fmt.Printf("下次选择  手动 · %s\n", terminal.Safe(manualProfile))
			} else if c.Routing.Enabled {
				fmt.Println("下次选择  自动路由")
			} else {
				fmt.Println("下次选择  默认方案")
			}
			if lastRequest == "" {
				fmt.Println("本次打开后尚未请求模型")
			} else {
				fmt.Printf("本次打开后最近请求  %s\n选择原因  %s\n", terminal.Safe(lastRequest), terminal.Safe(lastReason))
			}
			continue
		}
		if command == "/models" {
			fmt.Println("已配置的模型：")
			for _, name := range c.ProfileNames() {
				fmt.Println(" ", name)
			}
			continue
		}
		if strings.HasPrefix(command, "/model ") {
			name := strings.TrimSpace(strings.TrimPrefix(command, "/model "))
			if name == "auto" {
				manualProfile = ""
				fmt.Println("已恢复自动或默认模型选择。")
				continue
			}
			profile, selectErr := c.SelectProfile(name)
			if selectErr == nil {
				_, selectErr = agent.Client(profile)
			}
			if selectErr != nil {
				fmt.Fprintln(os.Stderr, "选择模型失败：", selectErr)
				continue
			}
			manualProfile = name
			fmt.Printf("已选择模型配置 %s（%s）。\n", name, profile.Model)
			continue
		}
		if command == "/sessions" || strings.HasPrefix(command, "/resume ") {
			var id string
			if command == "/sessions" {
				id, err = chooseSession(input, root, s.ID())
			} else {
				id = strings.TrimSpace(strings.TrimPrefix(command, "/resume "))
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					fmt.Println("再见。")
					return nil
				}
				if errors.Is(err, readline.ErrInterrupt) {
					fmt.Println("已取消选择会话。")
					continue
				}
				fmt.Fprintln(os.Stderr, err)
				continue
			}
			if id == "" {
				continue
			}
			if id == s.ID() {
				fmt.Println("当前已在此会话中。")
				continue
			}
			next, history, openErr := session.Open(id, root)
			if openErr != nil {
				fmt.Fprintln(os.Stderr, openErr)
				continue
			}
			if closeErr := s.Close(); closeErr != nil {
				_ = next.Close()
				return closeErr
			}
			s, messages = next, history
			workspace = new(tools.Workspace)
			lastRequest, lastReason = "", ""
			fmt.Printf("已恢复会话 %s\n", s.ID())
			printRecoveredConversation(messages)
			continue
		}
		if strings.HasPrefix(command, "/") {
			fmt.Println("未知命令，输入 /help 查看可用命令。")
			continue
		}
		decision, routeErr := c.RouteProfile(text, manualProfile)
		if routeErr != nil {
			fmt.Fprintln(os.Stderr, routeErr)
			continue
		}
		client, routeErr := agent.Client(decision.Profile)
		if routeErr != nil {
			fmt.Fprintln(os.Stderr, routeErr)
			continue
		}
		fmt.Printf("\n模型  %s（%s）\n", terminal.Safe(decision.Name), terminal.Safe(decision.Profile.Model))
		if e = s.AppendEvent("model_selection", map[string]string{"profile": decision.Name, "model": decision.Profile.Model, "reason": decision.Reason}); e != nil {
			return e
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		target, canDiscover := agent.Target(decision.Profile)
		if canDiscover && decision.Profile.ContextTokens <= 0 {
			resolver.Prefetch(target)
		}
		firstRequest := true
		runner := &agent.Runner{
			Session:    s,
			Workspace:  workspace,
			Root:       root,
			Permission: c.Permission,
			Client:     client,
			Profile:    decision.Name,
			Window:     decision.Profile.ContextTokens,
			Limits: func(ctx context.Context) modelinfo.Limits {
				var limits modelinfo.Limits
				if canDiscover {
					if firstRequest {
						limits = resolver.Resolve(ctx, target, decision.Profile.ContextTokens, 1500*time.Millisecond)
					} else {
						limits = resolver.Peek(target, decision.Profile.ContextTokens)
					}
				} else {
					limits = modelinfo.Limits{Window: decision.Profile.ContextTokens}
				}
				firstRequest = false
				if decision.Profile.ContextTokens > 0 {
					limits.Window = decision.Profile.ContextTokens
					limits.Source = "manual"
				}
				if limits.Window <= 0 {
					limits.Window = modelinfo.DefaultWindow
					limits.Source = "default"
				}
				fmt.Printf("上下文窗口  %d（%s）\n", limits.Window, terminal.Safe(limits.Source))
				return limits
			},
			Messages:   messages,
		}
		renderer := terminal.NewRenderer(os.Stdout)
		streamed := false
		e = runner.Send(ctx, text, func(ev agent.Event) {
			switch ev.Kind {
			case agent.EventRequestStart:
				lastRequest = decision.Name + " (" + decision.Profile.Model + ")"
				lastReason = decision.Reason
				if input.Interactive() {
					fmt.Println("正在等待模型回复…  Ctrl+C 取消")
				} else {
					fmt.Println("正在等待模型回复…")
				}
				renderer.StartReply()
				streamed = false
			case agent.EventDelta:
				renderer.WriteReply(ev.Text)
				streamed = true
			case agent.EventAssistantDone:
				streamed = renderer.EndReply()
			case agent.EventToolStart:
				fmt.Printf("\n工具 %d/%d  %s\n", ev.Index, ev.Count, terminal.Safe(ev.Tool))
				if ev.Command != "" {
					fmt.Printf("命令请求：\n%s\n", terminal.Safe(ev.Command))
				}
		case agent.EventToolOutput:
				renderer.WriteToolOutput(ev.Text)
			case agent.EventToolResult:
				renderer.EndReply()
				terminal.NewRenderer(os.Stdout).ToolResult(ev.Text)
			case agent.EventNotice:
				fmt.Printf("【上下文】%s\n", terminal.Safe(ev.Text))
			case agent.EventCommands:
				fmt.Println("\n本轮命令请求（是否执行及执行结果以上方工具结果为准）：")
				for i, command := range ev.Commands {
					fmt.Printf("%d. %s\n", i+1, terminal.Safe(command))
				}
			}
		}, input.Confirm)
		messages = runner.Messages
		stop()
		if e != nil {
			if streamed {
				fmt.Println("（回复已中断）")
			}
			if errors.Is(e, context.Canceled) {
				fmt.Fprintln(os.Stderr, "本次回复已取消。")
			} else {
				fmt.Fprintln(os.Stderr, "回复出错：", e)
			}
			if er := s.AppendEvent("error", map[string]string{"message": e.Error()}); er != nil {
				return er
			}
		} else if len(messages) > 0 {
			last := messages[len(messages)-1]
			if last.Role == "assistant" && last.Content == "" && len(last.ToolCalls) == 0 {
				fmt.Println("模型未返回文本。")
			}
		}
	}
}
