// Command topodiff computes visual architecture and topology diffs for Kubernetes and Docker Compose.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/rahmanhanan7/topodiff/internal/diff"
	"github.com/rahmanhanan7/topodiff/internal/loader"
	"github.com/rahmanhanan7/topodiff/internal/render"
	"github.com/rahmanhanan7/topodiff/internal/server"
)

var version = "0.1.0-dev"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		printUsage()
		return 2
	}

	switch args[0] {
	case "--version", "-v", "version":
		fmt.Printf("topodiff %s\n", version)
		return 0
	case "-h", "--help", "help":
		printUsage()
		return 0
	case "diff":
		return runDiffCmd(args[1:])
	case "git":
		return runGitCmd(args[1:])
	case "serve":
		return runServeCmd(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "topodiff error: unknown command %q\n\n", args[0])
		printUsage()
		return 2
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, `topodiff — Visual architecture & topology diff for Kubernetes and Docker Compose

Usage:
  topodiff diff  [flags] <base> <head>
  topodiff git   [flags] <base..head | base_ref>
  topodiff serve [flags] [<base> <head>]

Commands:
  diff    Compare two local YAML files or directories
  git     Compare two Git refs (main..HEAD) or a base ref against working tree
  serve   Start a live local web UI with Git branch switching and lazy YAML diffs

Common Flags:
  -f, --format string       Output format: terminal|mermaid|markdown|html|json (default "terminal")
  -o, --output string       Write output to file instead of stdout
      --changed-only        Only display changed components in terminal/mermaid output
      --fail-on-high-risk   Exit with code 2 if high-severity risks are detected`)
}

type commonOpts struct {
	format         string
	output         string
	changedOnly    bool
	failOnHighRisk bool
}

func registerCommonFlags(fs *flag.FlagSet, opts *commonOpts) {
	fs.StringVar(&opts.format, "format", "terminal", "Output format: terminal|mermaid|markdown|html|json")
	fs.StringVar(&opts.format, "f", "terminal", "Output format shorthand")
	fs.StringVar(&opts.output, "output", "", "Write output to file")
	fs.StringVar(&opts.output, "o", "", "Write output to file shorthand")
	fs.BoolVar(&opts.changedOnly, "changed-only", false, "Only show changed components")
	fs.BoolVar(&opts.failOnHighRisk, "fail-on-high-risk", false, "Exit with code 2 if high risks found")
}

// parseIntermixed parses flags even when positional arguments appear before or between flags.
func parseIntermixed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	cur := args
	for len(cur) > 0 {
		if err := fs.Parse(cur); err != nil {
			return nil, err
		}
		rem := fs.Args()
		if len(rem) == 0 {
			break
		}
		if rem[0] == "--" {
			pos = append(pos, rem[1:]...)
			break
		}
		pos = append(pos, rem[0])
		cur = rem[1:]
	}
	return pos, nil
}

func runDiffCmd(args []string) int {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	var opts commonOpts
	registerCommonFlags(fs, &opts)
	pos, err := parseIntermixed(fs, args)
	if err != nil {
		return 2
	}
	if len(pos) != 2 {
		fmt.Fprintln(os.Stderr, "usage: topodiff diff [flags] <base> <head>")
		return 2
	}

	basePath, headPath := pos[0], pos[1]
	baseGraph, err := loader.LoadFromPath(basePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "topodiff error: %v\n", err)
		return 1
	}
	headGraph, err := loader.LoadFromPath(headPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "topodiff error: %v\n", err)
		return 1
	}

	result := diff.Compare(baseGraph, headGraph, basePath, headPath)
	return emitAndExit(result, opts)
}

func runGitCmd(args []string) int {
	fs := flag.NewFlagSet("git", flag.ContinueOnError)
	var opts commonOpts
	var repoPath, subPath string
	registerCommonFlags(fs, &opts)
	fs.StringVar(&repoPath, "repo", ".", "Path inside the Git repository")
	fs.StringVar(&subPath, "path", "", "Optional subdirectory inside the repo")
	pos, err := parseIntermixed(fs, args)
	if err != nil {
		return 2
	}
	if len(pos) != 1 {
		fmt.Fprintln(os.Stderr, "usage: topodiff git [flags] <base..head | base_ref>")
		return 2
	}

	rev := pos[0]
	repoRoot, err := loader.ResolveGitRepoRoot(repoPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "topodiff error: %v\n", err)
		return 1
	}

	var result *diff.DiffResult
	if baseRef, headRef, hasRange := strings.Cut(rev, ".."); hasRange {
		if headRef == "" {
			headRef = "HEAD"
		}
		baseGraph, err := loader.LoadFromGit(repoRoot, baseRef, subPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "topodiff error: %v\n", err)
			return 1
		}
		headGraph, err := loader.LoadFromGit(repoRoot, headRef, subPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "topodiff error: %v\n", err)
			return 1
		}
		result = diff.Compare(baseGraph, headGraph, baseRef, headRef)
	} else {
		baseGraph, err := loader.LoadFromGit(repoRoot, rev, subPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "topodiff error: %v\n", err)
			return 1
		}
		target := repoRoot
		if subPath != "" {
			target = filepath.Join(repoRoot, subPath)
		}
		headGraph, err := loader.LoadFromPath(target)
		if err != nil {
			fmt.Fprintf(os.Stderr, "topodiff error: %v\n", err)
			return 1
		}
		result = diff.Compare(baseGraph, headGraph, rev, "working-tree")
	}

	return emitAndExit(result, opts)
}

func runServeCmd(args []string) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:8787", "HTTP listen address")
	repoPath := fs.String("repo", ".", "Path inside the Git repository")
	subPath := fs.String("path", "", "Optional subdirectory inside the repo")
	baseRef := fs.String("base", "", "Default base Git ref")
	headRef := fs.String("head", "working-tree", "Default head Git ref")
	openBrowser := fs.Bool("open", false, "Open default browser automatically")

	pos, err := parseIntermixed(fs, args)
	if err != nil {
		return 2
	}

	var cfg server.Config
	switch len(pos) {
	case 0:
		root, err := loader.ResolveGitRepoRoot(*repoPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "topodiff error: not in a git repository (pass <base> <head> directories or --repo): %v\n", err)
			return 1
		}
		cfg = server.Config{
			Mode:        "git",
			RepoRoot:    root,
			SubPath:     *subPath,
			DefaultBase: *baseRef,
			DefaultHead: *headRef,
		}
	case 2:
		cfg = server.Config{
			Mode:     "dir",
			BasePath: pos[0],
			HeadPath: pos[1],
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: topodiff serve [flags] [<base> <head>]")
		return 2
	}

	url := "http://" + *addr
	fmt.Fprintf(os.Stderr, "topodiff live UI listening at %s\n", url)
	if *openBrowser {
		openURL(url)
	}

	srv := server.New(cfg)
	if err := srv.ListenAndServe(*addr); err != nil {
		fmt.Fprintf(os.Stderr, "topodiff server error: %v\n", err)
		return 1
	}
	return 0
}

func openURL(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}

func emitAndExit(result *diff.DiffResult, opts commonOpts) int {
	var out string
	var err error

	switch opts.format {
	case "terminal":
		out = render.Terminal(result, opts.output == "" && render.IsTerminalTTY(), opts.changedOnly)
	case "mermaid":
		out = render.Mermaid(result, opts.changedOnly)
	case "markdown":
		out = render.PRMarkdown(result, opts.changedOnly)
	case "html":
		out, err = render.HTML(result)
	case "json":
		var b []byte
		b, err = json.MarshalIndent(result, "", "  ")
		out = string(b)
	default:
		fmt.Fprintf(os.Stderr, "topodiff error: unsupported format %q\n", opts.format)
		return 2
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "topodiff error: %v\n", err)
		return 1
	}

	if opts.output != "" {
		if dir := filepath.Dir(opts.output); dir != "." && dir != "" {
			if mkErr := os.MkdirAll(dir, 0o755); mkErr != nil {
				fmt.Fprintf(os.Stderr, "topodiff error: %v\n", mkErr)
				return 1
			}
		}
		if wErr := os.WriteFile(opts.output, []byte(out+"\n"), 0o644); wErr != nil {
			fmt.Fprintf(os.Stderr, "topodiff error: %v\n", wErr)
			return 1
		}
		fmt.Fprintf(os.Stderr, "Wrote topology diff to %s\n", opts.output)
	} else {
		fmt.Println(out)
	}

	if opts.failOnHighRisk && result.Summary.RisksHigh > 0 {
		return 2
	}
	return 0
}
