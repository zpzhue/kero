package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"kero/internal/provider"
	"kero/internal/terminal"
	"kero/internal/tools"
)

func runGoSemantic(ctx context.Context, args []string, root string, out io.Writer) error {
	const usage = "usage: kero go definition|references <file.go> <line> <byte-column>; kero go check <file.go>"
	if len(args) < 2 {
		return errors.New(usage)
	}
	op, path := args[0], args[1]
	params := map[string]any{"operation": op, "path": path}
	switch op {
	case "check":
		if len(args) != 2 {
			return errors.New(usage)
		}
	case "definition", "references":
		if len(args) != 4 {
			return errors.New(usage)
		}
		line, e1 := strconv.Atoi(args[2])
		col, e2 := strconv.Atoi(args[3])
		if e1 != nil || e2 != nil || line < 1 || col < 1 {
			return errors.New(usage)
		}
		params["line"], params["column"] = line, col
	default:
		return errors.New(usage)
	}
	js, _ := json.Marshal(params)
	result := tools.Execute(ctx, root, "auto", provider.ToolCall{Function: provider.FunctionCall{Name: "go_semantic", Arguments: string(js)}}, nil)
	fmt.Fprintln(out, terminal.Safe(result))
	if strings.HasPrefix(result, "Error:") {
		return errors.New("Go query did not complete")
	}
	return nil
}
