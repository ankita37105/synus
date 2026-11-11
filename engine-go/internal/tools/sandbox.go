package tools

// Sandboxed extraction of untrusted documents (PDF and XLSX).
//
// Why a child process: github.com/ledongthuc/pdf can recurse without bound
// (a self-referencing object-stream entry), loop forever (a cyclic page tree
// or /Extends chain) and inflate FlateDecode streams without a size limit;
// excelize builds whole rows in memory, so one row of cells that all point
// at a large shared string multiplies memory. A Go stack overflow and an
// out-of-memory error are fatal runtime errors that recover() cannot catch,
// so no in-process guard can make these libraries safe against hostile
// input. Every extraction therefore runs in a short-lived child process: the
// hub re-executes its own binary with SYNUS_INTERNAL_EXTRACT_WORKER set, and
// the init function below turns that process into a worker before main runs.
//
// The worker reads the document from stdin and writes the text to stdout.
// Limits:
//   - input size (maxExtractInput), checked by the parent before spawning;
//   - wall-clock timeout (extractTimeout); the parent kills the child;
//   - memory: debug.SetMemoryLimit plus a watchdog that exits the worker when
//     the runtime's mapped memory passes workerMemLimit (all platforms), and
//     on Linux hard RLIMIT_DATA / RLIMIT_CPU / RLIMIT_FSIZE limits;
//   - stack: debug.SetMaxStack, so runaway recursion dies quickly;
//   - output: the worker stops at maxExtractOutput bytes and the parent
//     discards anything beyond it;
//   - concurrency: at most maxExtractWorkers children at a time;
//   - environment: the child gets a minimal environment (no hub secrets).
//
// If the worker cannot be started, extraction fails. It never falls back to
// parsing in the hub process.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"strings"
	"time"

	"github.com/ledongthuc/pdf"
	"github.com/xuri/excelize/v2"
)

const (
	workerEnvKind = "SYNUS_INTERNAL_EXTRACT_WORKER"
	workerEnvTmp  = "SYNUS_INTERNAL_EXTRACT_TMP"

	kindPDF  = "pdf"
	kindXLSX = "xlsx"

	maxExtractInput   = 25 << 20  // larger than the 20 MB file limit
	maxExtractOutput  = 512 << 10 // bytes of text; read_file keeps 40000 runes
	maxExtractWorkers = 2

	workerMemLimit  = 384 << 20 // watchdog / soft limit
	workerMaxStack  = 64 << 20
	workerDataLimit = 1 << 30   // RLIMIT_DATA on Linux (hard backstop)
	workerTmpLimit  = 128 << 20 // excelize temp files (RLIMIT_FSIZE on Linux)

	// XLSX limits passed to excelize.
	xlsxUnzipLimit    = 64 << 20
	xlsxUnzipXMLLimit = 16 << 20
	xlsxMaxRows       = 5000
	xlsxMaxEntries    = 4096

	// Worker exit codes.
	exitOK         = 0
	exitUnreadable = 3
	exitPanic      = 4
	exitMemory     = 5
	exitIO         = 6
)

// extractTimeout bounds one extraction (wall clock). A variable for tests.
var extractTimeout = 20 * time.Second

var extractSem = make(chan struct{}, maxExtractWorkers)

var (
	errExtractUnreadable  = errors.New("unreadable document")
	errExtractTimeout     = errors.New("reading the document took too long")
	errExtractLimit       = errors.New("the document needs too much memory to read")
	errExtractFailed      = errors.New("could not read the document")
	errExtractUnavailable = errors.New("document reading is not available")
)

func init() {
	kind := os.Getenv(workerEnvKind)
	if kind == "" {
		return
	}
	os.Exit(runWorker(kind, os.Getenv(workerEnvTmp), os.Stdin, os.Stdout))
}

// ---- parent side ----

// cappedBuffer keeps the first max bytes and silently drops the rest (a
// write error would make exec report a failure for a successful child).
type cappedBuffer struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room < len(p) {
		if room > 0 {
			c.buf.Write(p[:room])
		}
		c.truncated = true
		return len(p), nil
	}
	c.buf.Write(p)
	return len(p), nil
}

// runExtract extracts text from data of the given kind in a sandboxed child.
func runExtract(ctx context.Context, kind string, data []byte) (string, error) {
	if len(data) == 0 {
		return "", errExtractUnreadable
	}
	if len(data) > maxExtractInput {
		return "", fmt.Errorf("the document is larger than the %d MB reading limit", maxExtractInput>>20)
	}
	select {
	case extractSem <- struct{}{}:
		defer func() { <-extractSem }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	exe, err := os.Executable()
	if err != nil {
		log.Printf("tools: extract worker unavailable: %v", err)
		return "", errExtractUnavailable
	}
	tmp, err := os.MkdirTemp("", "synus-extract-")
	if err != nil {
		log.Printf("tools: extract worker temp dir: %v", err)
		return "", errExtractUnavailable
	}
	defer os.RemoveAll(tmp)

	wctx, cancel := context.WithTimeout(ctx, extractTimeout)
	defer cancel()
	cmd := exec.CommandContext(wctx, exe)
	cmd.Dir = tmp
	cmd.Env = workerEnv(kind, tmp)
	cmd.Stdin = bytes.NewReader(data)
	out := &cappedBuffer{max: maxExtractOutput}
	errOut := &cappedBuffer{max: 2048}
	cmd.Stdout, cmd.Stderr = out, errOut
	cmd.WaitDelay = 2 * time.Second
	prepareWorker(cmd)

	err = cmd.Run()
	if err == nil {
		return strings.TrimSpace(strings.ToValidUTF8(out.buf.String(), "")), nil
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if wctx.Err() != nil {
		log.Printf("tools: %s extract worker killed after %s", kind, extractTimeout)
		return "", errExtractTimeout
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		switch ee.ExitCode() {
		case exitUnreadable:
			return "", errExtractUnreadable
		case exitMemory:
			log.Printf("tools: %s extract worker hit the memory limit", kind)
			return "", errExtractLimit
		}
	}
	msg := errOut.buf.String()
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		msg = msg[:i]
	}
	log.Printf("tools: %s extract worker failed: %v %s", kind, err, msg)
	return "", errExtractFailed
}

// workerEnv is the child's whole environment: the hub's environment holds
// secrets and is not passed on.
func workerEnv(kind, tmp string) []string {
	env := []string{workerEnvKind + "=" + kind, workerEnvTmp + "=" + tmp, "TMPDIR=" + tmp}
	if runtime.GOOS == "windows" {
		env = append(env, "TMP="+tmp, "TEMP="+tmp)
		if v := os.Getenv("SystemRoot"); v != "" {
			env = append(env, "SystemRoot="+v)
		}
	}
	return env
}

// ---- worker side ----

func runWorker(kind, tmp string, in io.Reader, out io.Writer) (code int) {
	limitWorker()
	defer func() {
		if r := recover(); r != nil {
			code = exitPanic
		}
	}()
	data, err := io.ReadAll(io.LimitReader(in, maxExtractInput+1))
	if err != nil {
		return exitIO
	}
	if len(data) > maxExtractInput {
		return exitUnreadable
	}
	var txt string
	switch kind {
	case kindPDF:
		txt, err = pdfText(data, maxExtractOutput)
	case kindXLSX:
		txt, err = xlsxText(data, tmp, maxExtractOutput)
	case kindDOCX, kindPPTX, kindODF, kindEPUB, kindZIP:
		txt, err = zipWorkerText(kind, data, maxExtractOutput)
	default:
		return exitIO
	}
	if err != nil {
		return exitUnreadable
	}
	if len(txt) > maxExtractOutput {
		txt = txt[:maxExtractOutput]
	}
	if _, err := io.WriteString(out, txt); err != nil {
		return exitIO
	}
	return exitOK
}

// limitWorker applies the in-process limits and starts the memory watchdog.
func limitWorker() {
	runtime.GOMAXPROCS(2)
	debug.SetMaxStack(workerMaxStack)
	debug.SetMemoryLimit(workerMemLimit / 2)
	setWorkerRlimits()
	go memoryWatchdog(workerMemLimit)
}

// memoryWatchdog exits the worker once the memory the Go runtime holds passes
// limit. It is portable; on Linux RLIMIT_DATA is the hard backstop for a
// single allocation that jumps past the limit between two samples.
func memoryWatchdog(limit uint64) {
	samples := []metrics.Sample{
		{Name: "/memory/classes/total:bytes"},
		{Name: "/memory/classes/heap/released:bytes"},
	}
	t := time.NewTicker(5 * time.Millisecond)
	defer t.Stop()
	for range t.C {
		metrics.Read(samples)
		if samples[0].Value.Kind() != metrics.KindUint64 || samples[1].Value.Kind() != metrics.KindUint64 {
			continue
		}
		if used := samples[0].Value.Uint64() - samples[1].Value.Uint64(); used > limit {
			os.Exit(exitMemory)
		}
	}
}

// pdfText runs inside the worker.
func pdfText(data []byte, budget int) (string, error) {
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	n := r.NumPage()
	if n > maxPDFPages {
		n = maxPDFPages
	}
	for i := 1; i <= n && sb.Len() < budget; i++ {
		p := r.Page(i)
		if p.V.IsNull() {
			continue
		}
		txt, err := p.GetPlainText(nil)
		if err != nil {
			continue
		}
		sb.WriteString(strings.TrimSpace(txt))
		sb.WriteString("\n\n")
	}
	return strings.TrimSpace(sb.String()), nil
}

// xlsxText runs inside the worker.
func xlsxText(data []byte, tmp string, budget int) (string, error) {
	if err := checkZip(data, xlsxUnzipLimit, xlsxMaxEntries); err != nil {
		return "", err
	}
	f, err := excelize.OpenReader(bytes.NewReader(data), excelize.Options{
		UnzipSizeLimit: xlsxUnzipLimit, UnzipXMLSizeLimit: xlsxUnzipXMLLimit, TmpDir: tmp,
	})
	if err != nil {
		return "", err
	}
	defer f.Close()
	var sb strings.Builder
	for _, name := range f.GetSheetList() {
		if sb.Len() >= budget {
			break
		}
		rows, err := f.Rows(name)
		if err != nil {
			continue
		}
		fmt.Fprintf(&sb, "## %s\n", name)
		for i := 0; rows.Next(); i++ {
			if i >= xlsxMaxRows || sb.Len() >= budget {
				sb.WriteString("... (more rows)\n")
				break
			}
			cols, err := rows.Columns()
			if err != nil {
				break
			}
			sb.WriteString(strings.Join(cols, "\t"))
			sb.WriteByte('\n')
		}
		_ = rows.Close()
		sb.WriteByte('\n')
	}
	return strings.TrimSpace(sb.String()), nil
}
