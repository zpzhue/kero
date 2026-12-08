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
	"github.com/spf13/pflag"
	"kero/internal/agent"
	"kero/internal/config"
	"kero/internal/modelinfo"
	"kero/internal/session"
	"kero/internal/terminal"
	"kero/internal/tools"
	"kero/internal/tui"
	"kero/internal/worktree"
)

var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "kero:", err)
		os.Exit(1)
	}
}
func run() error {
	if len(os.Args) > 1 && os.Args[1] == "changes" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		root, err := os.Getwd()
		if err != nil {
			return err
		}
		return runChanges(ctx, os.Args[2:], root, os.Stdout)
	}
	if len(os.Args) > 1 && os.Args[1] == "go" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		root, err := os.Getwd()
		if err != nil {
			return err
		}
		return runGoSemantic(ctx, os.Args[2:], root, os.Stdout)
	}
	if len(os.Args) > 1 && os.Args[1] == "delegate" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		root, err := os.Getwd()
		if err != nil {
			return err
		}
		return runDelegate(ctx, os.Args[2:], root, os.Stdout)
	}

	if len(os.Args) > 1 && os.Args[1] == "worktree" {
		if len(os.Args) != 3 {
			return errors.New("usage: kero worktree <new-path>")
		}
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
		defer cancel()
		root, err := os.Getwd()
		if err != nil {
			return err
		}
		path, err := worktree.CreateDetached(ctx, root, os.Args[2])
		if err != nil {
			return err
		}
		fmt.Println("Detached workspace created:")
		fmt.Println(terminal.Safe(path))
		fmt.Println("Run Kero from that directory. This is not a shell sandbox.")
		return nil
	}
	if len(os.Args) > 1 && os.Args[1] == "doctor" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		return runDoctor(ctx, os.Args[2:], os.Stdout)
	}
	if len(os.Args) > 1 && os.Args[1] == "run" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		root, err := os.Getwd()
		if err != nil {
			return err
		}
		root, err = filepath.EvalSymlinks(root)
		if err != nil {
			return err
		}
		return runHeadless(ctx, os.Args[2:], root, os.Stdout)
	}

	if len(os.Args) > 1 && os.Args[1] == "config" {
		if len(os.Args) == 3 && os.Args[2] == "path" {
			p, e := config.Path()
			if e == nil {
				fmt.Println(p)
			}
			return e
		}
		if len(os.Args) != 2 {
			return errors.New("usage: kero config [path]")
		}
		c, e := config.Load()
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return e
		}
		_, e = config.ConfigureMenu(bufio.NewReader(os.Stdin), c)
		if errors.Is(e, config.ErrCancelled) {
			fmt.Println("Configuration cancelled; no changes saved.")
			return nil
		}
		return e
	}
	opts, e := parseStartupOptions(os.Args[1:])
	if errors.Is(e, flag.ErrHelp) {
		return nil
	}
	if e != nil {
		return e
	}
	if opts.version {
		fmt.Println("kero " + version)
		return nil
	}
	root, e := os.Getwd()
	if e != nil {
		return e
	}
	root, e = filepath.EvalSymlinks(root)
	if e != nil {
		return e
	}
	resume, e := startupResume(root, opts, terminal.Interactive(), tui.SelectSession)
	if errors.Is(e, readline.ErrInterrupt) || errors.Is(e, io.EOF) {
		fmt.Println("Session selection cancelled.")
		return nil
	}
	if e != nil {
		return e
	}
	if opts.selectSession && resume == "" {
		return nil
	}
	stdin := bufio.NewReader(os.Stdin)
	c, e := config.Load()
	if errors.Is(e, os.ErrNotExist) {
		fmt.Println("Welcome to Kero. Please configure it first.")
		c, e = config.Configure(stdin, config.Config{})
	}
	if e != nil {
		return e
	}
	c, e = c.ForWorkspace(root)
	if e != nil {
		return e
	}
	// A launch-time restriction must not change the stored user config.
	if opts.plan {
		c.Permission = "plan"
	}
	s, messages, e := session.Open(resume, root)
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
			PlanLocked: opts.plan || c.ProjectPlanOnly,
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
	fmt.Printf("Kero\nWorkspace  %s\nSession    %s\nDefault model  %s    Permission  %s\n", terminal.Safe(root), s.ID(), terminal.Safe(c.Model), c.Permission)
	if input.Interactive() {
		fmt.Println("Enter to send; end a line with \\ to continue; /help for commands")
	}
	fmt.Println()
	if resume != "" {
		fmt.Printf("Saved model selection (not proof of a request): %s\n", terminal.Safe(s.SavedModelSelection()))
		printRecoveredConversation(messages)
	}
	manualProfile := ""
	var lastRequest, lastReason string
	resolver := modelinfo.NewResolver(modelinfo.Options{})
	workspace := new(tools.Workspace)
	for {
		text, err := input.Read()
		if errors.Is(err, io.EOF) {
			fmt.Println("Goodbye.")
			return nil
		}
		if err != nil {
			if errors.Is(err, readline.ErrInterrupt) {
				fmt.Println("Input cancelled.")
				continue
			}
			return err
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		command := strings.TrimSpace(text)
		if command == "/exit" {
			fmt.Println("Goodbye.")
			return nil
		}
		if command == "/help" {
			terminal.PrintHelp()
			continue
		}
		if command == "/status" {
			fmt.Printf("Session  %s\nWorkspace  %s\nPermission  %s\nDefault model  %s\n", s.ID(), terminal.Safe(root), c.Permission, terminal.Safe(c.Model))
			if manualProfile != "" {
				fmt.Printf("Next selection  manual: %s\n", terminal.Safe(manualProfile))
			} else if c.Routing.Enabled {
				fmt.Println("Next selection  automatic routing")
			} else {
				fmt.Println("Next selection  default profile")
			}
			if lastRequest == "" {
				fmt.Println("No model request since this session was opened")
			} else {
				fmt.Printf("Last request since opening  %s\nSelection reason  %s\n", terminal.Safe(lastRequest), terminal.Safe(lastReason))
			}
			continue
		}
		if command == "/models" {
			fmt.Println("Configured models:")
			for _, name := range c.ProfileNames() {
				fmt.Println(" ", name)
			}
			continue
		}
		if strings.HasPrefix(command, "/model ") {
			name := strings.TrimSpace(strings.TrimPrefix(command, "/model "))
			if name == "auto" {
				manualProfile = ""
				fmt.Println("Restored automatic or default model selection.")
				continue
			}
			profile, selectErr := c.SelectProfile(name)
			if selectErr == nil {
				_, selectErr = agent.Client(profile)
			}
			if selectErr != nil {
				fmt.Fprintln(os.Stderr, "Cannot select model:", selectErr)
				continue
			}
			manualProfile = name
			fmt.Printf("Selected profile %s (%s).\n", name, profile.Model)
			continue
		}
		if command == "/rename" || strings.HasPrefix(command, "/rename ") {
			title := strings.TrimSpace(strings.TrimPrefix(command, "/rename"))
			if title == "" {
				fmt.Println("Usage: /rename <title>")
			} else if err := s.AppendEvent("title", map[string]string{"title": title}); err != nil {
				fmt.Fprintln(os.Stderr, "Cannot rename session:", err)
			} else {
				fmt.Println("Session title updated.")
			}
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
					fmt.Println("Goodbye.")
					return nil
				}
				if errors.Is(err, readline.ErrInterrupt) {
					fmt.Println("Session selection cancelled.")
					continue
				}
				fmt.Fprintln(os.Stderr, err)
				continue
			}
			if id == "" {
				continue
			}
			if id == s.ID() {
				fmt.Println("Already in this session.")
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
			fmt.Printf("Restored session %s\n", s.ID())
			fmt.Printf("Saved model selection (not proof of a request): %s\n", terminal.Safe(s.SavedModelSelection()))
			printRecoveredConversation(messages)
			continue
		}
		if strings.HasPrefix(command, "/") {
			fmt.Println("Unknown command. Type /help for available commands.")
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
		fmt.Printf("\nModel  %s (%s)\n", terminal.Safe(decision.Name), terminal.Safe(decision.Profile.Model))
		if e = s.AppendEvent("model_selection", map[string]string{"profile": decision.Name, "model": decision.Profile.Model, "reason": decision.Reason}); e != nil {
			return e
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		target, canDiscover := agent.Target(decision.Profile)
		if canDiscover && decision.Profile.ContextTokens <= 0 {
			resolver.Prefetch(target)
		}
		firstRequest := true
		var review *config.Profile
		if c.ReviewProfile != "" {
			if choice, err := c.SelectProfile(c.ReviewProfile); err == nil {
				review = &choice
			}
		}
		runner := &agent.Runner{
			ReviewProfile: review,
			Session:       s,
			Workspace:     workspace,
			Root:          root,
			Permission:    c.Permission,
			Client:        client,
			Profile:       decision.Name,
			Window:        decision.Profile.ContextTokens,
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
				fmt.Printf("Context window  %d (%s)\n", limits.Window, terminal.Safe(limits.Source))
				return limits
			},
			Messages: messages,
		}
		renderer := terminal.NewRenderer(os.Stdout)
		streamed := false
		e = runner.Send(ctx, text, func(ev agent.Event) {
			switch ev.Kind {
			case agent.EventRequestStart:
				lastRequest = decision.Name + " (" + decision.Profile.Model + ")"
				lastReason = decision.Reason
				if input.Interactive() {
					fmt.Println("Waiting for model response... Ctrl+C to cancel")
				} else {
					fmt.Println("Waiting for model response...")
				}
				renderer.StartReply()
				streamed = false
			case agent.EventDelta:
				renderer.WriteReply(ev.Text)
				streamed = true
			case agent.EventAssistantDone:
				streamed = renderer.EndReply()
			case agent.EventToolStart:
				fmt.Printf("\nTool %d/%d  %s\n", ev.Index, ev.Count, terminal.Safe(ev.Tool))
				if ev.Command != "" {
					fmt.Printf("Command requested:\n%s\n", terminal.Safe(ev.Command))
				}
			case agent.EventToolResult:
				renderer.EndReply()
				if ev.Outcome.State != "" {
					fmt.Printf("Command status: %s\n", ev.Outcome.Label())
				}
				terminal.NewRenderer(os.Stdout).ToolResult(ev.Text)
			case agent.EventNotice:
				fmt.Printf("[Notice] %s\n", terminal.Safe(ev.Text))
			}
		}, input.Confirm)
		messages = runner.Messages
		stop()
		if e != nil {
			if streamed {
				// Finish the partial reply (pending rune and open line) before
				// the interruption label, so the label starts on its own line.
				renderer.EndReply()
				fmt.Println("(Reply interrupted)")
			}
			if errors.Is(e, context.Canceled) {
				fmt.Fprintln(os.Stderr, "Reply cancelled.")
			} else {
				fmt.Fprintln(os.Stderr, "Reply failed:", e)
			}
			if er := s.AppendEvent("error", map[string]string{"message": e.Error()}); er != nil {
				return er
			}
		} else if len(messages) > 0 {
			last := messages[len(messages)-1]
			if last.Role == "assistant" && last.Content == "" && len(last.ToolCalls) == 0 {
				fmt.Println("The model returned no text.")
			}
		}
	}
}

type startupOptions struct {
	resume        string
	selectSession bool
	continueLast  bool
	version       bool
	plan          bool
}

type sessionIDValue struct{ target *string }

func (v sessionIDValue) String() string         { return *v.target }
func (v sessionIDValue) Set(value string) error { *v.target = value; return nil }
func (v sessionIDValue) Type() string           { return "<session-id>" }

func parseStartupOptions(args []string) (startupOptions, error) {
	var opts startupOptions
	fs := pflag.NewFlagSet("kero", pflag.ContinueOnError)
	fs.SetInterspersed(false)
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: kero [options]\n       kero config [path]\n       kero doctor [options]\n       kero run [options] \"prompt\"\n       kero delegate [options] \"task\"\n       kero go definition|references|check ...\n\nOptions:")
		fs.PrintDefaults()
	}
	fs.VarP(sessionIDValue{target: &opts.resume}, "resume", "s", "Resume the specified session")
	fs.BoolVarP(&opts.selectSession, "select", "r", false, "Interactively select a session in the current workspace")
	fs.BoolVarP(&opts.continueLast, "continue", "c", false, "Resume the most recently updated session in the current workspace")
	fs.BoolVarP(&opts.version, "version", "v", false, "Show version")
	fs.BoolVar(&opts.plan, "plan", false, "Inspect files without allowing edits or shell commands")
	var help bool
	fs.BoolVarP(&help, "help", "h", false, "Show help")
	args, longResume, shortResume, err := normalizeStartupArgs(args)
	if err != nil {
		return opts, err
	}
	if err := fs.Parse(args); err != nil {
		return opts, err
	}
	if help {
		fs.Usage()
		return opts, flag.ErrHelp
	}
	if fs.NArg() != 0 {
		return opts, fmt.Errorf("unexpected positional argument %q; see --help", fs.Arg(0))
	}
	if longResume && shortResume {
		return opts, errors.New("--resume and -s cannot be used together")
	}
	hasResume := fs.Changed("resume")
	if hasResume && strings.TrimSpace(opts.resume) == "" {
		return opts, errors.New("--resume or -s requires a session ID")
	}
	modes := 0
	for _, set := range []bool{hasResume, opts.selectSession, opts.continueLast, opts.version} {
		if set {
			modes++
		}
	}
	if modes > 1 {
		fs.Usage()
		return opts, errors.New("conflicting options")
	}
	return opts, nil
}

// normalizeStartupArgs preserves the standard flag package's single-dash long
// options and double-dash shorthand forms, without rewriting option values.
func normalizeStartupArgs(args []string) ([]string, bool, bool, error) {
	normalized := make([]string, 0, len(args))
	longResume, shortResume := false, false
	expectValue, positional := false, false
	for _, arg := range args {
		if expectValue {
			normalized = append(normalized, arg)
			expectValue = false
			continue
		}
		if positional || arg == "--" || !strings.HasPrefix(arg, "-") || arg == "-" {
			positional = true
			normalized = append(normalized, arg)
			continue
		}
		name, _, hasValue := strings.Cut(arg, "=")
		switch name {
		case "-resume", "-select", "-continue", "-version", "-help":
			arg = "-" + arg
			name = "-" + name
		case "--s", "--r", "--c", "--v", "--h":
			arg = arg[1:]
			name = name[1:]
		}
		if strings.HasPrefix(name, "-") && !strings.HasPrefix(name, "--") && len(name) > 2 {
			return nil, false, false, fmt.Errorf("unknown option %q; see --help", name)
		}
		if name == "--resume" || name == "-s" {
			longResume = longResume || name == "--resume"
			shortResume = shortResume || name == "-s"
			expectValue = !hasValue
		}
		normalized = append(normalized, arg)
	}
	return normalized, longResume, shortResume, nil
}

func startupResume(root string, opts startupOptions, interactive bool, choose func([]session.Summary) (string, error)) (string, error) {
	if opts.selectSession && !interactive {
		return "", errors.New("-r requires an interactive terminal; use -c or --resume <id>")
	}
	if !opts.selectSession && !opts.continueLast {
		return opts.resume, nil
	}
	sessions, err := session.List(root)
	if err != nil {
		return "", err
	}
	if len(sessions) == 0 {
		return "", errors.New("no resumable sessions in this workspace; run kero without options to start a new session")
	}
	if opts.continueLast {
		return sessions[0].ID, nil
	}
	return choose(sessions)
}
