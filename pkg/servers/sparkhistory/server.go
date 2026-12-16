// Package sparkhistory provides an MCP server exposing the Spark History
// Server eino tools.
package sparkhistory

import (
	"context"

	emperrors "emperror.dev/errors"

	sparkhistorytool "github.com/webcenter-fr/eino-ext/components/tool/sparkhistory"
	mcpserver "github.com/webcenter-fr/go-mcp-platform/pkg/mcp"
)

// NewServer builds an MCP server exposing all Spark History Server tools.
//
// Every Spark History Server request is a read-only GET, so the approval gate
// is a no-op but the wiring stays uniform with the other families. The
// instance argument is "instance". Construction is lazy: no request is made to
// the Spark History Server at build time, so an unreachable server only fails
// on the first tool call.
func NewServer(ctx context.Context, configs sparkhistorytool.Configs, cfg *mcpserver.Config) (*mcpserver.Server, error) {
	tools, err := sparkhistorytool.NewAllTools(ctx, configs)
	if err != nil {
		return nil, emperrors.Wrap(err, "failed to create sparkhistory tools")
	}
	if cfg == nil {
		cfg = &mcpserver.Config{}
	}
	if cfg.Name == "" {
		cfg.Name = "sparkhistory"
	}
	cfg.Tools = tools
	cfg.WriteTools = sparkhistorytool.WriteToolNames()
	cfg.InstanceParam = "instance"
	return mcpserver.NewServer(ctx, cfg)
}
