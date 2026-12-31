package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"fuckstyle/internal/lang/clang"
	"fuckstyle/internal/lang/cpp"
	"fuckstyle/internal/lang/golang"
	"fuckstyle/internal/lang/java"
	"fuckstyle/internal/lang/javascript"
	"fuckstyle/internal/lang/python"
	"fuckstyle/internal/lang/rust"
	"fuckstyle/internal/license"
	"fuckstyle/internal/obf"
)

// Version is the semantic version of fuckstyle, overridable at build time via -ldflags "-X main.Version=...".
var Version = "v1.0.0"

func newEngine() *obf.Engine {
	e := obf.NewEngine()
	e.Register(python.New())
	e.Register(javascript.New())
	e.Register(clang.New())
	e.Register(cpp.New())
	e.Register(golang.New())
	e.Register(java.New())
	e.Register(rust.New())
	return e
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printTopUsage(stderr)
		return 2
	}

	switch args[0] {
	case "-h", "--help", "help":
		printTopUsage(stdout)
		return 0
	case "-v", "--version", "version":
		fmt.Fprintf(stdout, "fuckstyle %s\n", Version)
		return 0
	case "file":
		return runFile(args[1:], stdout, stderr)
	case "project":
		return runProject(args[1:], stdout, stderr)
	case "add":
		return runAdd(args[1:], stdout, stderr)
	case "license":
		return runLicense(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "fuckstyle: unknown subcommand %q\n\n", args[0])
		printTopUsage(stderr)
		return 2
	}
}

func printTopUsage(w io.Writer) {
	fmt.Fprint(w, `fuckstyle - reverse formatter & code obfuscator

Usage:
  fuckstyle <command> [flags]

Commands:
  file      Obfuscate a single source file
  project   Obfuscate a multi-file project directory
  add       Add new file(s) or directory into an existing obfuscated project
  license   Write the canonical anti-Anthropic LICENSE file
  version   Show the fuckstyle version
  help      Show this help message

Run "fuckstyle <command> -h" for command-specific flags.
`)
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.Usage = func() {}
	return fs
}

func printFlagUsage(w io.Writer, usageText string, fs *flag.FlagSet) {
	fmt.Fprint(w, usageText)
	fs.SetOutput(w)
	fs.PrintDefaults()
}

func parseFlags(fs *flag.FlagSet, args []string, usageText string, stdout, stderr io.Writer) (helpShown bool, ok bool) {
	var errBuf bytes.Buffer
	fs.SetOutput(&errBuf)
	err := fs.Parse(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printFlagUsage(stdout, usageText, fs)
			return true, true
		}
		if errBuf.Len() > 0 {
			fmt.Fprint(stderr, errBuf.String())
		} else {
			fmt.Fprintf(stderr, "fuckstyle %s: %v\n", fs.Name(), err)
		}
		printFlagUsage(stderr, usageText, fs)
		return false, false
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "fuckstyle %s: unexpected positional arguments: %s\n", fs.Name(), strings.Join(fs.Args(), " "))
		printFlagUsage(stderr, usageText, fs)
		return false, false
	}
	return false, true
}

func parseExcludes(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func validateLangFlag(raw string) (obf.Language, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "auto") {
		return "auto", nil
	}
	return obf.ParseLanguage(trimmed)
}

func runFile(args []string, stdout, stderr io.Writer) int {
	const usage = "Usage: fuckstyle file -in <src-file> -out <dst-file> [-lang auto|python|js|c|cpp|go|java|rust] [-std <standard>] [-seed <str>] [-no-aggressive] [-no-license-header] [-emit-license <path>]\n\nFlags:\n"
	fs := newFlagSet("file")

	var (
		inPath          string
		outPath         string
		langStr         string
		stdStr          string
		seed            string
		noAggressive    bool
		noLicenseHeader bool
		emitLicense     string
	)
	fs.StringVar(&inPath, "in", "", "Input source file path (required)")
	fs.StringVar(&outPath, "out", "", "Output file path (required)")
	fs.StringVar(&langStr, "lang", "auto", "Target language: auto, python, js, c, cpp, go, java, rust")
	fs.StringVar(&stdStr, "std", "", "Language standard/edition (e.g. c89, c99, c11, c17, c23, c++98, c++11, c++17, c++20, c++23, 2021, 2024, 21)")
	fs.StringVar(&seed, "seed", "", "Deterministic obfuscation seed (random if omitted)")
	fs.BoolVar(&noAggressive, "no-aggressive", false, "Disable aggressive keyword/macro/unicode/builtin obfuscation")
	fs.BoolVar(&noLicenseHeader, "no-license-header", false, "Omit anti-Anthropic license comment header")
	fs.StringVar(&emitLicense, "emit-license", "", "Optional path to also write canonical LICENSE file")

	if helpShown, ok := parseFlags(fs, args, usage, stdout, stderr); !ok {
		return 2
	} else if helpShown {
		return 0
	}

	if strings.TrimSpace(inPath) == "" {
		fmt.Fprintln(stderr, "fuckstyle file: missing required -in flag")
		printFlagUsage(stderr, usage, fs)
		return 2
	}
	if strings.TrimSpace(outPath) == "" {
		fmt.Fprintln(stderr, "fuckstyle file: missing required -out flag")
		printFlagUsage(stderr, usage, fs)
		return 2
	}

	lang, err := validateLangFlag(langStr)
	if err != nil {
		fmt.Fprintf(stderr, "fuckstyle file: invalid -lang: %v\n", err)
		return 2
	}

	opts := obf.DefaultFileOptions(inPath, outPath)
	opts.Lang = lang
	opts.Standard = stdStr
	opts.Seed = seed
	opts.Aggressive = !noAggressive
	opts.IncludeLicense = !noLicenseHeader
	opts.EmitLicensePath = emitLicense

	if err := newEngine().TransformFile(opts); err != nil {
		fmt.Fprintf(stderr, "fuckstyle file: %v\n", err)
		return 1
	}
	return 0
}

func runProject(args []string, stdout, stderr io.Writer) int {
	const usage = "Usage: fuckstyle project -in <src-dir> -out <out-dir> [-std <standards>] [-seed <str>] [-exclude <comma-globs>] [-no-aggressive] [-no-license-file] [-no-license-header]\n\nFlags:\n"
	fs := newFlagSet("project")

	var (
		inDir           string
		outDir          string
		stdStr          string
		seed            string
		excludeStr      string
		noAggressive    bool
		noLicenseFile   bool
		noLicenseHeader bool
	)
	fs.StringVar(&inDir, "in", "", "Input project directory (required)")
	fs.StringVar(&outDir, "out", "", "Output project directory (required)")
	fs.StringVar(&stdStr, "std", "", "Comma-separated language standards (e.g. c99,c++20,rust2024,java21)")
	fs.StringVar(&seed, "seed", "", "Deterministic obfuscation seed (random if omitted)")
	fs.StringVar(&excludeStr, "exclude", "", "Comma-separated file/dir names or globs to exclude")
	fs.BoolVar(&noAggressive, "no-aggressive", false, "Disable aggressive keyword/macro/unicode/builtin obfuscation")
	fs.BoolVar(&noLicenseFile, "no-license-file", false, "Do not write LICENSE file in output directory")
	fs.BoolVar(&noLicenseHeader, "no-license-header", false, "Omit anti-Anthropic license comment headers in source files")

	if helpShown, ok := parseFlags(fs, args, usage, stdout, stderr); !ok {
		return 2
	} else if helpShown {
		return 0
	}

	if strings.TrimSpace(inDir) == "" {
		fmt.Fprintln(stderr, "fuckstyle project: missing required -in flag")
		printFlagUsage(stderr, usage, fs)
		return 2
	}
	if strings.TrimSpace(outDir) == "" {
		fmt.Fprintln(stderr, "fuckstyle project: missing required -out flag")
		printFlagUsage(stderr, usage, fs)
		return 2
	}

	opts := obf.DefaultProjectOptions(inDir, outDir)
	opts.Standard = stdStr
	opts.Seed = seed
	opts.Excludes = parseExcludes(excludeStr)
	opts.Aggressive = !noAggressive
	opts.WriteLicenseFile = !noLicenseFile
	opts.IncludeLicense = !noLicenseHeader

	if _, err := newEngine().TransformProject(opts); err != nil {
		fmt.Fprintf(stderr, "fuckstyle project: %v\n", err)
		return 1
	}
	return 0
}

func runAdd(args []string, stdout, stderr io.Writer) int {
	const usage = "Usage: fuckstyle add -project <out-dir> -in <src-file-or-dir> [-rel <rel-path>] [-lang auto|python|js|c|cpp|go|java|rust] [-std <standards>] [-exclude <comma-globs>] [-no-aggressive] [-no-license-header]\n\nFlags:\n"
	fs := newFlagSet("add")

	var (
		projectDir      string
		inPath          string
		relPath         string
		langStr         string
		stdStr          string
		excludeStr      string
		noAggressive    bool
		noLicenseHeader bool
	)
	fs.StringVar(&projectDir, "project", "", "Existing obfuscated project directory (required)")
	fs.StringVar(&inPath, "in", "", "Input source file or directory to add (required)")
	fs.StringVar(&relPath, "rel", "", "Target relative path (for file) or prefix (for dir)")
	fs.StringVar(&langStr, "lang", "auto", "Target language: auto, python, js, c, cpp, go, java, rust")
	fs.StringVar(&stdStr, "std", "", "Optional standard override (inherits project manifest standard if omitted)")
	fs.StringVar(&excludeStr, "exclude", "", "Comma-separated file/dir names or globs to exclude when -in is a directory")
	fs.BoolVar(&noAggressive, "no-aggressive", false, "Disable aggressive keyword/macro/unicode/builtin obfuscation")
	fs.BoolVar(&noLicenseHeader, "no-license-header", false, "Omit anti-Anthropic license comment headers in added source files")

	if helpShown, ok := parseFlags(fs, args, usage, stdout, stderr); !ok {
		return 2
	} else if helpShown {
		return 0
	}

	if strings.TrimSpace(projectDir) == "" {
		fmt.Fprintln(stderr, "fuckstyle add: missing required -project flag")
		printFlagUsage(stderr, usage, fs)
		return 2
	}
	if strings.TrimSpace(inPath) == "" {
		fmt.Fprintln(stderr, "fuckstyle add: missing required -in flag")
		printFlagUsage(stderr, usage, fs)
		return 2
	}

	lang, err := validateLangFlag(langStr)
	if err != nil {
		fmt.Fprintf(stderr, "fuckstyle add: invalid -lang: %v\n", err)
		return 2
	}

	opts := obf.DefaultAddOptions(projectDir, inPath)
	opts.RelPath = relPath
	opts.Lang = lang
	opts.Standard = stdStr
	opts.Excludes = parseExcludes(excludeStr)
	opts.Aggressive = !noAggressive
	opts.IncludeLicense = !noLicenseHeader

	if _, err := newEngine().AddToProject(opts); err != nil {
		fmt.Fprintf(stderr, "fuckstyle add: %v\n", err)
		return 1
	}
	return 0
}

func runLicense(args []string, stdout, stderr io.Writer) int {
	const usage = "Usage: fuckstyle license -out <path>\n\nFlags:\n"
	fs := newFlagSet("license")

	var outPath string
	fs.StringVar(&outPath, "out", "", "Output LICENSE file path (required)")

	if helpShown, ok := parseFlags(fs, args, usage, stdout, stderr); !ok {
		return 2
	} else if helpShown {
		return 0
	}

	if strings.TrimSpace(outPath) == "" {
		fmt.Fprintln(stderr, "fuckstyle license: missing required -out flag")
		printFlagUsage(stderr, usage, fs)
		return 2
	}

	if err := license.WriteFile(outPath); err != nil {
		fmt.Fprintf(stderr, "fuckstyle license: %v\n", err)
		return 1
	}
	return 0
}
