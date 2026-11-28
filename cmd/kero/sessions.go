package main

import (
	"fmt"
	"strconv"
	"strings"

	"kero/internal/provider"
	"kero/internal/session"
	"kero/internal/terminal"
)

// chooseSession lists only sessions belonging to the current workspace.
func chooseSession(input *terminal.Input, root, current string) (string, error) {
	sessions, err := session.List(root)
	if err != nil {
		return "", err
	}
	if len(sessions) == 0 {
		fmt.Println("No saved sessions in this workspace.")
		return "", nil
	}
	query, err := input.Prompt("Search title, preview or ID (leave empty for all): ")
	if err != nil {
		return "", err
	}
	query = strings.ToLower(strings.TrimSpace(query))
	filtered := sessions[:0]
	for _, s := range sessions {
		if strings.Contains(strings.ToLower(s.Title+" "+s.Preview+" "+s.ID), query) {
			filtered = append(filtered, s)
		}
	}
	sessions = filtered
	if len(sessions) == 0 {
		fmt.Println("No matching sessions; try a different search.")
		return "", nil
	}
	fmt.Println("Sessions in this workspace, most recently updated first:")
	for i, s := range sessions {
		marker := ""
		if s.ID == current {
			marker = "  [current]"
		}
		preview := terminal.Safe(s.Preview)
		if preview == "" {
			preview = "no user messages"
		}
		fmt.Printf("%d. %s%s  %s\n   %s\n   %s\n", i+1, s.Updated.Local().Format("2006-01-02 15:04"), marker, terminal.Safe(s.Title), preview, s.ID)
	}
	for {
		text, err := input.Prompt("Select a number (0 to cancel): ")
		if err != nil {
			return "", err
		}
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		n, err := strconv.Atoi(text)
		if err != nil || n < 0 || n > len(sessions) {
			fmt.Println("Invalid number; try again.")
			continue
		}
		if n == 0 {
			fmt.Println("Session selection cancelled.")
			return "", nil
		}
		return sessions[n-1].ID, nil
	}
}

func printRecoveredConversation(messages []provider.Message) {
	task, state := session.RecoverySummary(messages)
	if task != "" {
		fmt.Printf("Latest task (saved history): %s\n", terminal.Safe(task))
	}
	fmt.Printf("History status: %s\nSaved history differs from the context sent with the next request; omissions will be reported.\n", state)
	count := 0
	for _, m := range messages {
		if (m.Role == "user" || m.Role == "assistant") && m.Content != "" {
			count++
		}
	}
	if count == 0 {
		fmt.Println("No conversation history")
		return
	}
	fmt.Printf("Conversation history: %d messages\n", count)
	for _, m := range messages {
		if (m.Role == "user" || m.Role == "assistant") && m.Content != "" {
			label := "You"
			if m.Role == "assistant" {
				label = "Assistant"
			}
			fmt.Printf("\n%s\n%s\n", label, terminal.Safe(m.Content))
		} else if m.Role == "tool" && m.Content == "execution status unknown" {
			fmt.Println("\nTool execution status unknown; inspect the workspace.")
		}
	}
	fmt.Println("\nEnd of history")
}
