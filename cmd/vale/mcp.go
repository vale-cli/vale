package main

import (
	"os"
	"os/exec"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/mcp"
)

// runMCP serves the MCP tools over stdin and stdout.
func runMCP(_ []string, flags *core.CLIFlags) error {
	server, err := mcp.NewServer(flags, version)
	if err != nil {
		return err
	}
	server.Sync = func() (string, error) { return syncForMCP(flags) }
	return server.Serve(os.Stdin, os.Stdout)
}

// syncForMCP runs `vale sync` as its own process, so what it prints is the
// tool's answer and stays out of the protocol's stream.
func syncForMCP(flags *core.CLIFlags) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	args := []string{"sync", "--plain-progress"}
	if flags.Path != "" {
		args = append(args, "--config", flags.Path)
	}
	if flags.IgnoreGlobal {
		args = append(args, "--no-global")
	}
	out, err := exec.Command(self, args...).CombinedOutput()
	return string(out), err
}
