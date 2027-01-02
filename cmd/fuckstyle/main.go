package main

import (
	"bufio"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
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
var Version = "v1.1.0"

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
	os.Exit(runWithInput(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	return runWithInput(args, nil, stdout, stderr)
}

func runWithInput(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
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
		return runFile(args[1:], stdin, stdout, stderr)
	case "project":
		return runProject(args[1:], stdin, stdout, stderr)
	case "add":
		return runAdd(args[1:], stdout, stderr)
	case "deobf", "restore":
		return runDeobf(args[1:], stdout, stderr)
	case "keygen":
		return runKeygen(args[1:], stdout, stderr)
	case "license":
		return runLicense(args[1:], stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "fuckstyle: unknown subcommand %q\n\n", args[0])
		printTopUsage(stderr)
		return 2
	}
}

func makeLicensePrompt(stdin io.Reader, stderr io.Writer) obf.LicensePromptFunc {
	if stdin == nil {
		return nil
	}
	// If stdin is os.Stdin and not a TTY (piped/CI), treat as non-interactive unless redirected by tests
	if f, ok := stdin.(*os.File); ok {
		if fi, err := f.Stat(); err == nil && (fi.Mode()&os.ModeCharDevice) == 0 {
			return nil
		}
	}
	return func(existingPath string) (obf.LicensePolicy, error) {
		reader := bufio.NewReader(stdin)
		for {
			fmt.Fprintf(stderr, "Existing LICENSE found at %s.\nChoose action — [o]verwrite / [k]eep original / [a]ppend anti-Anthropic terms: ", existingPath)
			line, err := reader.ReadString('\n')
			if err != nil && len(strings.TrimSpace(line)) == 0 {
				return "", fmt.Errorf("existing LICENSE at %s: no interactive response (pass -license-policy overwrite|keep|append)", existingPath)
			}
			ans := strings.ToLower(strings.TrimSpace(line))
			switch ans {
			case "o", "overwrite", "y", "yes":
				return obf.LicensePolicyOverwrite, nil
			case "k", "keep", "n", "no":
				return obf.LicensePolicyKeep, nil
			case "a", "append":
				return obf.LicensePolicyAppend, nil
			default:
				fmt.Fprintf(stderr, "Invalid choice %q. Please enter o (overwrite), k (keep), or a (append).\n", ans)
			}
		}
	}
}

func printTopUsage(w io.Writer) {
	fmt.Fprintf(w, `fuckstyle %s - reverse formatter & code obfuscator

Usage:
  fuckstyle <command> [flags]

Commands:
  file      Obfuscate a single source file (and emit a standalone .fsmap mapping file)
  project   Obfuscate a multi-file project directory
  add       Add new file(s) or directory into an existing obfuscated project
  deobf     Deobfuscate (restore) a single file or project using its mapping file
  keygen    Generate a 512-bit master key for authenticated mapping encryption
  license   Write the canonical anti-Anthropic LICENSE file
  version   Show the fuckstyle version
  help      Show this help message

Run "fuckstyle <command> -h" for command-specific flags.
`, Version)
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

func runFile(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	const usage = "Usage: fuckstyle file -in <file> -out <file> [options]\n\nFlags:\n"
	fs := newFlagSet("file")

	var (
		inPath           string
		outPath          string
		langStr          string
		stdStr           string
		seed             string
		mapPath          string
		mapFormatStr     string
		noMap            bool
		encryptMap       bool
		keyPath          string
		noAggressive     bool
		noLicenseHeader  bool
		emitLicense      string
		licensePolicyStr string
	)
	fs.StringVar(&inPath, "in", "", "Input source file path (required)")
	fs.StringVar(&outPath, "out", "", "Output file path (required)")
	fs.StringVar(&langStr, "lang", "auto", "Target language: auto, python, js, c, cpp, go, java, rust")
	fs.StringVar(&stdStr, "std", "", "Language standard/edition (e.g. c89, c23, c++98, c++20, 2021, 2024, 21)")
	fs.StringVar(&seed, "seed", "", "Deterministic obfuscation seed (random if omitted)")
	fs.StringVar(&mapPath, "map", "", "Custom mapping output path (default: <out>.fsmap.<fmt>[.fsenc])")
	fs.StringVar(&mapFormatStr, "map-format", "json", "Mapping format: json, bin")
	fs.BoolVar(&noMap, "no-map", false, "Do not write a standalone mapping file")
	fs.BoolVar(&encryptMap, "encrypt", false, "Encrypt mapping file (HKDF-SHA3-512 + AES-256-GCM)")
	fs.StringVar(&keyPath, "key", "", "Master key file path (default: ~/.fscfg/master.key; implies -encrypt)")
	fs.BoolVar(&noAggressive, "no-aggressive", false, "Disable aggressive keyword/macro/unicode/packer obfuscation")
	fs.BoolVar(&noLicenseHeader, "no-license-header", false, "Omit anti-Anthropic license comment header")
	fs.StringVar(&emitLicense, "emit-license", "", "Optional path to also write canonical LICENSE file")
	fs.StringVar(&licensePolicyStr, "license-policy", "ask", "Action if -emit-license target exists: ask, overwrite, keep, append")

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
	mapFmt, err := obf.ParseMapFormat(mapFormatStr)
	if err != nil {
		fmt.Fprintf(stderr, "fuckstyle file: invalid -map-format: %v\n", err)
		return 2
	}
	licPolicy, err := obf.ParseLicensePolicy(licensePolicyStr)
	if err != nil {
		fmt.Fprintf(stderr, "fuckstyle file: invalid -license-policy: %v\n", err)
		return 2
	}

	opts := obf.DefaultFileOptions(inPath, outPath)
	opts.Lang = lang
	opts.Standard = stdStr
	opts.Seed = seed
	opts.MapPath = mapPath
	opts.MapFormat = mapFmt
	opts.NoMap = noMap
	opts.EncryptMap = encryptMap
	opts.KeyPath = keyPath
	opts.Aggressive = !noAggressive
	opts.IncludeLicense = !noLicenseHeader
	opts.EmitLicensePath = emitLicense
	opts.LicensePolicy = licPolicy
	opts.LicensePrompt = makeLicensePrompt(stdin, stderr)

	if err := newEngine().TransformFile(opts); err != nil {
		fmt.Fprintf(stderr, "fuckstyle file: %v\n", err)
		return 1
	}
	return 0
}

func runProject(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	const usage = "Usage: fuckstyle project -in <dir> -out <dir> [options]\n\nFlags:\n"
	fs := newFlagSet("project")

	var (
		inDir            string
		outDir           string
		stdStr           string
		seed             string
		excludeStr       string
		mapPath          string
		mapFormatStr     string
		encryptMap       bool
		keyPath          string
		noAggressive     bool
		noLicenseFile    bool
		noLicenseHeader  bool
		licensePolicyStr string
	)
	fs.StringVar(&inDir, "in", "", "Input project directory (required)")
	fs.StringVar(&outDir, "out", "", "Output project directory (required)")
	fs.StringVar(&stdStr, "std", "", "Comma-separated language standards (e.g. c99,c++20,rust2024,java21)")
	fs.StringVar(&seed, "seed", "", "Deterministic obfuscation seed (random if omitted)")
	fs.StringVar(&excludeStr, "exclude", "", "Comma-separated file/dir names or globs to exclude")
	fs.StringVar(&mapPath, "map", "", "Custom mapping output path (default: <out>/.fuckstyle/manifest.<fmt>[.fsenc])")
	fs.StringVar(&mapFormatStr, "map-format", "json", "Mapping format: json, bin")
	fs.BoolVar(&encryptMap, "encrypt", false, "Encrypt mapping file (HKDF-SHA3-512 + AES-256-GCM)")
	fs.StringVar(&keyPath, "key", "", "Master key file path (default: ~/.fscfg/master.key; implies -encrypt)")
	fs.BoolVar(&noAggressive, "no-aggressive", false, "Disable aggressive keyword/macro/unicode/packer obfuscation")
	fs.BoolVar(&noLicenseFile, "no-license-file", false, "Do not write LICENSE file in output directory")
	fs.BoolVar(&noLicenseHeader, "no-license-header", false, "Omit anti-Anthropic license comment headers in source files")
	fs.StringVar(&licensePolicyStr, "license-policy", "ask", "Action if input dir already has LICENSE: ask, overwrite, keep, append")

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
	mapFmt, err := obf.ParseMapFormat(mapFormatStr)
	if err != nil {
		fmt.Fprintf(stderr, "fuckstyle project: invalid -map-format: %v\n", err)
		return 2
	}
	licPolicy, err := obf.ParseLicensePolicy(licensePolicyStr)
	if err != nil {
		fmt.Fprintf(stderr, "fuckstyle project: invalid -license-policy: %v\n", err)
		return 2
	}

	opts := obf.DefaultProjectOptions(inDir, outDir)
	opts.Standard = stdStr
	opts.Seed = seed
	opts.Excludes = parseExcludes(excludeStr)
	opts.MapPath = mapPath
	opts.MapFormat = mapFmt
	opts.EncryptMap = encryptMap
	opts.KeyPath = keyPath
	opts.Aggressive = !noAggressive
	opts.WriteLicenseFile = !noLicenseFile
	opts.IncludeLicense = !noLicenseHeader
	opts.LicensePolicy = licPolicy
	opts.LicensePrompt = makeLicensePrompt(stdin, stderr)

	if _, err := newEngine().TransformProject(opts); err != nil {
		fmt.Fprintf(stderr, "fuckstyle project: %v\n", err)
		return 1
	}
	return 0
}

func runAdd(args []string, stdout, stderr io.Writer) int {
	const usage = "Usage: fuckstyle add -project <dir> -in <path> [options]\n\nFlags:\n"
	fs := newFlagSet("add")

	var (
		projectDir      string
		inPath          string
		relPath         string
		langStr         string
		stdStr          string
		excludeStr      string
		mapPath         string
		mapFormatStr    string
		encryptMap      bool
		keyPath         string
		noAggressive    bool
		noLicenseHeader bool
	)
	fs.StringVar(&projectDir, "project", "", "Existing obfuscated project directory (required)")
	fs.StringVar(&inPath, "in", "", "Input source file or directory to add (required)")
	fs.StringVar(&relPath, "rel", "", "Target relative path (for file) or prefix (for dir)")
	fs.StringVar(&langStr, "lang", "auto", "Target language: auto, python, js, c, cpp, go, java, rust")
	fs.StringVar(&stdStr, "std", "", "Optional standard override (inherits project manifest standard if omitted)")
	fs.StringVar(&excludeStr, "exclude", "", "Comma-separated file/dir names or globs to exclude when -in is a directory")
	fs.StringVar(&mapPath, "map", "", "Custom project mapping file path (auto-discovers .fuckstyle/manifest.{json,fsbin})")
	fs.StringVar(&mapFormatStr, "map-format", "auto", "Mapping format: auto (preserve existing), json, bin")
	fs.BoolVar(&encryptMap, "encrypt", false, "Encrypt mapping file (preserved automatically if already encrypted)")
	fs.StringVar(&keyPath, "key", "", "Master key file path for encrypted mapping (default: ~/.fscfg/master.key)")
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
	mapFmt, err := obf.ParseMapFormat(mapFormatStr)
	if err != nil {
		fmt.Fprintf(stderr, "fuckstyle add: invalid -map-format: %v\n", err)
		return 2
	}

	opts := obf.DefaultAddOptions(projectDir, inPath)
	opts.RelPath = relPath
	opts.Lang = lang
	opts.Standard = stdStr
	opts.Excludes = parseExcludes(excludeStr)
	opts.MapPath = mapPath
	opts.MapFormat = mapFmt
	opts.EncryptMap = encryptMap
	opts.KeyPath = keyPath
	opts.Aggressive = !noAggressive
	opts.IncludeLicense = !noLicenseHeader

	if _, err := newEngine().AddToProject(opts); err != nil {
		fmt.Fprintf(stderr, "fuckstyle add: %v\n", err)
		return 1
	}
	return 0
}

func runDeobf(args []string, stdout, stderr io.Writer) int {
	const usage = "Usage: fuckstyle deobf -in <path> -out <path> [options]\n       fuckstyle deobf -project <dir> -out <dir> [options]\n\nFlags:\n"
	fs := newFlagSet("deobf")

	var (
		inPath     string
		projectDir string
		outPath    string
		mapPath    string
		keyPath    string
		noVerify   bool
	)
	fs.StringVar(&inPath, "in", "", "Obfuscated file or project directory path")
	fs.StringVar(&projectDir, "project", "", "Obfuscated project directory path")
	fs.StringVar(&outPath, "out", "", "Restored output file or directory path (required)")
	fs.StringVar(&mapPath, "map", "", "Mapping file path (auto-discovers default .fsmap.* or .fuckstyle/manifest.*)")
	fs.StringVar(&keyPath, "key", "", "Master key file path for encrypted mapping (default: ~/.fscfg/master.key)")
	fs.BoolVar(&noVerify, "no-verify", false, "Skip verifying obfuscated file SHA-256 against recorded output hash")

	if helpShown, ok := parseFlags(fs, args, usage, stdout, stderr); !ok {
		return 2
	} else if helpShown {
		return 0
	}

	if strings.TrimSpace(outPath) == "" {
		fmt.Fprintln(stderr, "fuckstyle deobf: missing required -out flag")
		printFlagUsage(stderr, usage, fs)
		return 2
	}
	if strings.TrimSpace(inPath) == "" && strings.TrimSpace(projectDir) == "" {
		fmt.Fprintln(stderr, "fuckstyle deobf: missing required -in or -project flag")
		printFlagUsage(stderr, usage, fs)
		return 2
	}

	eng := newEngine()
	if strings.TrimSpace(projectDir) != "" {
		if _, err := eng.DeobfuscateProject(obf.DeobfProjectOptions{
			ProjectDir: projectDir,
			OutputDir:  outPath,
			MapPath:    mapPath,
			KeyPath:    keyPath,
			SkipVerify: noVerify,
		}); err != nil {
			fmt.Fprintf(stderr, "fuckstyle deobf: %v\n", err)
			return 1
		}
		return 0
	}

	info, err := os.Stat(inPath)
	if err != nil {
		fmt.Fprintf(stderr, "fuckstyle deobf: stat %s: %v\n", inPath, err)
		return 1
	}
	if info.IsDir() {
		if _, err := eng.DeobfuscateProject(obf.DeobfProjectOptions{
			ProjectDir: inPath,
			OutputDir:  outPath,
			MapPath:    mapPath,
			KeyPath:    keyPath,
			SkipVerify: noVerify,
		}); err != nil {
			fmt.Fprintf(stderr, "fuckstyle deobf: %v\n", err)
			return 1
		}
		return 0
	}

	if _, err := eng.DeobfuscateFile(obf.DeobfFileOptions{
		InputPath:  inPath,
		OutputPath: outPath,
		MapPath:    mapPath,
		KeyPath:    keyPath,
		SkipVerify: noVerify,
	}); err != nil {
		fmt.Fprintf(stderr, "fuckstyle deobf: %v\n", err)
		return 1
	}
	return 0
}

func runKeygen(args []string, stdout, stderr io.Writer) int {
	const usage = "Usage: fuckstyle keygen [-out <key-path>] [-force]\n\nFlags:\n"
	fs := newFlagSet("keygen")

	var (
		outPath string
		force   bool
	)
	fs.StringVar(&outPath, "out", "", "Output key file path (default: ~/.fscfg/master.key)")
	fs.BoolVar(&force, "force", false, "Overwrite existing key file if present")

	if helpShown, ok := parseFlags(fs, args, usage, stdout, stderr); !ok {
		return 2
	} else if helpShown {
		return 0
	}

	resolved, fp, err := obf.GenerateKeyFile(outPath, force)
	if err != nil {
		fmt.Fprintf(stderr, "fuckstyle keygen: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Generated 512-bit master key (HKDF-SHA3-512 + AES-256-GCM)\nPath: %s\nFingerprint: %s\n", resolved, fp)
	return 0
}

func runLicense(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	const usage = "Usage: fuckstyle license -out <path> [options]\n\nFlags:\n"
	fs := newFlagSet("license")

	var (
		outPath          string
		licensePolicyStr string
	)
	fs.StringVar(&outPath, "out", "", "Output LICENSE file path (required)")
	fs.StringVar(&licensePolicyStr, "license-policy", "ask", "Action if target LICENSE already exists: ask, overwrite, keep, append")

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
	licPolicy, err := obf.ParseLicensePolicy(licensePolicyStr)
	if err != nil {
		fmt.Fprintf(stderr, "fuckstyle license: invalid -license-policy: %v\n", err)
		return 2
	}

	if existingPath := license.FindExistingInDir(filepath.Dir(outPath), filepath.Base(outPath)); existingPath != "" {
		existing, readErr := os.ReadFile(existingPath)
		if readErr != nil {
			fmt.Fprintf(stderr, "fuckstyle license: %v\n", readErr)
			return 1
		}
		action, pErr := obf.ResolveLicenseConflict(existingPath, licPolicy, makeLicensePrompt(stdin, stderr))
		if pErr != nil {
			fmt.Fprintf(stderr, "fuckstyle license: %v\n", pErr)
			return 1
		}
		switch action {
		case obf.LicensePolicyOverwrite:
			if err := license.WriteFile(existingPath); err != nil {
				fmt.Fprintf(stderr, "fuckstyle license: %v\n", err)
				return 1
			}
		case obf.LicensePolicyAppend:
			if err := license.WriteContent(existingPath, license.AppendToContent(existing)); err != nil {
				fmt.Fprintf(stderr, "fuckstyle license: %v\n", err)
				return 1
			}
		case obf.LicensePolicyKeep:
			return 0
		}
		return 0
	}

	if err := license.WriteFile(outPath); err != nil {
		fmt.Fprintf(stderr, "fuckstyle license: %v\n", err)
		return 1
	}
	return 0
}
