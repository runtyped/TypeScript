package loader

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"testing/fstest"
	"time"

	"github.com/microsoft/TypeScript/tsc/internal/ast"
	"github.com/microsoft/TypeScript/tsc/internal/bundled"
	"github.com/microsoft/TypeScript/tsc/internal/compiler"
	"github.com/microsoft/TypeScript/tsc/internal/core"
	"github.com/microsoft/TypeScript/tsc/internal/transformers/runtyped"
	"github.com/microsoft/TypeScript/tsc/internal/tsoptions"
	"github.com/microsoft/TypeScript/tsc/internal/tspath"
	"github.com/microsoft/TypeScript/tsc/internal/vfs"
	"github.com/microsoft/TypeScript/tsc/internal/vfs/cachedvfs"
	"github.com/microsoft/TypeScript/tsc/internal/vfs/osvfs"
	"github.com/microsoft/TypeScript/tsc/internal/vfs/vfstest"
)

// ReflectionMode controls how reflection is applied.
type ReflectionMode string

const (
	// ReflectionDefault enables reflection for all types.
	ReflectionDefault ReflectionMode = "default"
	// ReflectionNever disables all reflection.
	ReflectionNever ReflectionMode = "never"
	// ReflectionExplicit only reflects types marked with @reflection JSDoc.
	ReflectionExplicit ReflectionMode = "explicit"
)

// LoaderOptions configures the Loader.
type LoaderOptions struct {
	// Reflection overrides the tsconfig.json reflection setting for every file.
	// If empty, each file's mode comes from tsconfig.json (see
	// runtyped.ReflectionConfig); without a `reflection` field, or without a
	// tsconfig.json at all, files are reflected in "default" mode.
	Reflection ReflectionMode

	// TsConfig is the absolute path of the tsconfig.json whose reflection
	// settings apply to every transformed file, like `tsc -p`. If empty, each
	// file uses the nearest tsconfig.json above it.
	TsConfig string

	// CompilerOptions merged with defaults.
	CompilerOptions *core.CompilerOptions
}

// globalMu serializes all loader transforms across all loader instances.
// This is necessary because the reflection mode override is a process-global
// value used during compilation, and concurrent transforms with different
// modes would race.
var globalMu sync.Mutex

// Loader is a stateful transformer that manages file state across transforms.
// It is the Go equivalent of DeepkitLoader, designed for use by bundlers
// and build tools that need to transform TypeScript files one at a time
// while maintaining cross-file type resolution.
type Loader struct {
	mu      sync.Mutex
	options LoaderOptions

	// knownFiles stores source code by path for cross-file resolution
	knownFiles map[string]string

	// fileTimes tracks when each file was last modified (for VFS)
	fileTimes map[string]time.Time
}

// NewLoader creates a new Loader with the given options.
func NewLoader(opts LoaderOptions) *Loader {
	if opts.CompilerOptions == nil {
		opts.CompilerOptions = &core.CompilerOptions{}
	}
	return &Loader{
		options:    opts,
		knownFiles: make(map[string]string),
		fileTimes:  make(map[string]time.Time),
	}
}

// Transform transforms a TypeScript source file with type reflection.
// The path must be an absolute path — it's used for cross-file type resolution.
// Returns the transformed JavaScript.
func (l *Loader) Transform(source, path string) (string, error) {
	// Update known files (compileAndEmit will hold the lock for the rest)
	l.mu.Lock()
	l.knownFiles[path] = source
	l.fileTimes[path] = time.Now()
	l.mu.Unlock()

	return l.compileAndEmit(source, path)
}

// compileAndEmit creates a Program with the known files and emits JS for the target file.
func (l *Loader) compileAndEmit(source, path string) (string, error) {
	// Hold the global lock for the entire compile to prevent race on reflectionModeOverride
	globalMu.Lock()
	defer globalMu.Unlock()

	l.mu.Lock()
	files := maps.Clone(l.knownFiles)
	l.mu.Unlock()

	// Build VFS: overlay known files on real filesystem
	fsMap := make(map[string]any)
	for filePath, content := range files {
		fsMap[filePath] = &fstest.MapFile{
			Data: []byte(content),
		}
	}

	// Create VFS from map, wrap with bundled lib files
	baseFS := vfstest.FromMap(fsMap, tspath.CaseSensitive)
	baseFS = bundled.WrapFS(baseFS)

	// Also wrap with real OS filesystem so node_modules and other files are accessible
	osFS := osvfs.FS()
	overlayFS := &overlayFS{base: baseFS, overlay: osFS}

	fs := cachedvfs.From(overlayFS)

	// Determine compiler options
	compilerOptions := l.options.CompilerOptions.Clone()
	if compilerOptions.Target == core.ScriptTargetNone {
		compilerOptions.Target = core.ScriptTargetESNext
	}
	if compilerOptions.Module == core.ModuleKindNone {
		compilerOptions.Module = core.ModuleKindESNext
	}
	if compilerOptions.ModuleResolution == core.ModuleResolutionKindUnknown {
		compilerOptions.ModuleResolution = core.ModuleResolutionKindNodeNext
	}
	compilerOptions.AllowJs = core.TSTrue
	// Don't force "use strict" — let source directives pass through
	compilerOptions.AlwaysStrict = core.TSFalse

	// An explicit reflection mode overrides tsconfig.json for every file.
	runtyped.SetReflectionModeOverride(string(l.options.Reflection))
	defer runtyped.SetReflectionModeOverride("") // reset after compile

	if l.options.TsConfig != "" {
		configPath, ok := tspath.TryRootedFilePathFromAbsolute(l.options.TsConfig)
		if !ok {
			return "", fmt.Errorf("tsconfig path must be absolute: %s", l.options.TsConfig)
		}
		compilerOptions.ConfigFilePath = configPath
	}

	rootedPath, ok := tspath.TryRootedFilePathFromAbsolute(path)
	if !ok {
		return "", fmt.Errorf("path must be absolute: %s", path)
	}
	currentDir := rootedPath.Directory()

	host := compiler.NewCompilerHost(fs, bundled.LibPath(), nil, nil, nil)

	config := tsoptions.NewParsedCommandLine(
		compilerOptions,
		[]tspath.RootedFilePath{rootedPath},
		nil,
		currentDir,
		fs.CaseSensitivity(),
	)

	program, err := compiler.NewProgram(context.Background(), compiler.ProgramOptions{
		Config: config,
		Host:   host,
	})
	if err != nil {
		return "", err
	}

	// Find the target source file
	var targetFile *ast.SourceFile
	for _, sf := range program.GetSourceFiles() {
		if sf.FileName() == rootedPath {
			targetFile = sf
			break
		}
	}
	if targetFile == nil {
		return "", fmt.Errorf("source file not found in program: %s", path)
	}

	// Emit and capture output
	var output string
	emitResult := program.Emit(context.Background(), compiler.EmitOptions{
		TargetSourceFiles: []*ast.SourceFile{targetFile},
		WriteFile: func(fileName tspath.RootedFilePath, text string, _ *compiler.WriteFileData) error {
			output = text
			return nil
		},
	})
	if emitResult == nil {
		return "", errors.New("emit returned nil result")
	}

	// Collect diagnostics
	var diags []string
	for _, d := range program.GetSyntacticDiagnostics(context.Background(), targetFile) {
		diags = append(diags, string(d.MessageKey()))
	}
	for _, d := range program.GetSemanticDiagnostics(context.Background(), targetFile) {
		diags = append(diags, string(d.MessageKey()))
	}

	_ = diags // diagnostics are non-fatal for transform purposes

	return output, nil
}

// overlayFS combines a base VFS with an overlay VFS.
// Files in the base VFS take precedence; if not found, fall through to overlay.
type overlayFS struct {
	base    vfs.FS
	overlay vfs.FS
}

func (o *overlayFS) CaseSensitivity() tspath.CaseSensitivity {
	return tspath.CaseSensitive
}

func (o *overlayFS) FileExists(path tspath.RootedFilePath) bool {
	if o.base.FileExists(path) {
		return true
	}
	return o.overlay.FileExists(path)
}

func (o *overlayFS) ReadFile(path tspath.RootedFilePath) (string, bool) {
	if contents, ok := o.base.ReadFile(path); ok {
		return contents, true
	}
	return o.overlay.ReadFile(path)
}

func (o *overlayFS) WriteFile(path tspath.RootedFilePath, data string) error {
	return o.overlay.WriteFile(path, data)
}

func (o *overlayFS) AppendFile(path tspath.RootedFilePath, data string) error {
	return o.overlay.AppendFile(path, data)
}

func (o *overlayFS) Remove(path tspath.RootedPath) error {
	return o.overlay.Remove(path)
}

func (o *overlayFS) Chtimes(path tspath.RootedPath, aTime time.Time, mTime time.Time) error {
	return o.overlay.Chtimes(path, aTime, mTime)
}

func (o *overlayFS) DirectoryExists(path tspath.RootedDirectoryPath) bool {
	if o.base.DirectoryExists(path) {
		return true
	}
	return o.overlay.DirectoryExists(path)
}

func (o *overlayFS) GetAccessibleEntries(path tspath.RootedDirectoryPath) vfs.Entries {
	if o.base.DirectoryExists(path) {
		return o.base.GetAccessibleEntries(path)
	}
	return o.overlay.GetAccessibleEntries(path)
}

func (o *overlayFS) Stat(path tspath.RootedPath) vfs.FileInfo {
	if fi := o.base.Stat(path); fi != nil {
		return fi
	}
	return o.overlay.Stat(path)
}

func (o *overlayFS) Realpath(path tspath.RootedPath) tspath.RootedPath {
	if o.base.FileExists(tspath.RootedFilePathFromPath(path)) {
		return path
	}
	return o.overlay.Realpath(path)
}

// ensure tspath is used (for path normalization utilities)
var _ = tspath.GetNormalizedAbsolutePath

// suppress unused import warning for strings
var _ = strings.Contains
