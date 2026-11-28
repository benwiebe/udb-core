# udb-lite on ESP32: Feasibility Analysis

> **Status:** Exploration only. Not on the roadmap.
> **Date:** 2026-11-17

---

## Background

The question was whether udb could run on an ESP32 microcontroller, specifically the ESP32-S3 with 2 MB RAM and 8 MB flash. The short answer is **no** — udb as it exists cannot be compiled for or run on any ESP32 variant. However, a simplified "udb-lite" targeting TinyGo is theoretically feasible.

---

## Why Full udb Cannot Run on ESP32

### RAM Requirements

A typical Go application like udb needs roughly:

| Component | Estimated RAM |
|---|---|
| Go runtime + GC | ~5–10 MB |
| Standard library (loaded packages) | ~2–5 MB |
| GLFW display context + framebuffers | ~5–20 MB+ |
| Image processing buffers | Variable, depends on display size |
| Plugin/datasource overhead | Variable |

**Total minimum: ~15–30 MB of RAM** for a basic run.

The ESP32-S3 has **2 MB of RAM** total — **7.5x to 15x less** than the minimum.

### Fundamental Barriers

1. **Architecture mismatch**: Go's official toolchain does not support the **Xtensa LX7** architecture used by ESP32 chips. Go supports `amd64`, `arm64`, `arm` (Cortex-A series), `riscv64`, and `wasm` — not Xtensa or Cortex-M series microcontrollers.

2. **CGO dependencies**: udb depends on `go-gl/glfw` and `go-rpi-rgb-led-matrix`, which require CGO and native C libraries. These cannot be cross-compiled for embedded targets without a full toolchain.

3. **Flash is insufficient**: The ESP32-S3 has **8 MB of flash**. A stripped Go binary for a supported architecture typically starts at **5–10 MB** even for trivial programs. udb with its dependencies would far exceed this.

4. **No OS**: ESP32 runs FreeRTOS (a real-time OS), not Linux. GLFW, termbox, and the Go runtime all expect a POSIX-compatible environment.

---

## ESP32 Variant Support in TinyGo

[TinyGo](https://tinygo.org/) (the Go subset for microcontrollers) supports several ESP32 variants as of version 0.41:

| Variant | Architecture | TinyGo Support | SRAM | PSRAM (external) |
|---|---|---|---|---|
| **ESP32-C3** | RISC-V 32-bit | ✓ (WiFi) | 400 KB | Up to 8 MB |
| **ESP32-S3** | Xtensa LX7 | ✓ (WiFi) | 512 KB | Up to 8 MB |
| **ESP32 (original)** | Xtensa LX6 | ✓ (WiFi) | 520 KB | Up to 8 MB |
| **ESP32-P4** | RISC-V 32-bit | Flashing support only | 768 KB | Up to 32 MB |

None can run udb, but the ESP32-S3 is the most viable target for a udb-lite experiment.

---

## udb-lite: What Would Need to Change

### The Good News: Architecture Already Supports It

udb-core's design is well-suited for simplification. The `Display` interface is just two methods:

```go
type Display interface {
    Render(img image.Image) error
    CloseDisplay()
}
```

Backends are registered via a factory pattern, so swapping the display driver is already a first-class operation. The scheduler is a simple loop over boards with timing. The plugin system uses `init()` registration — all patterns that work in TinyGo.

### Component-by-Component Rewrite Plan

#### 1. Configuration: `encoding/json` → Compile-time Constants

**Problem:** `encoding/json` is **not supported** in TinyGo because it depends on `reflect`, which TinyGo only partially implements.

**Solution:** Replace JSON config with compile-time constants. For an embedded device, hard-coding display dimensions, board list, and datasource config as Go constants/structs is idiomatic. Alternatives:

- Manual config parser (simple key-value or TOML-like)
- Embedded config file with `go:embed` (supported in TinyGo) + custom parser

**Impact:** High effort, but the config structs are simple — just strings and ints.

#### 2. Display: `image.Image` → `tinygo.org/x/drivers/pixel`

**Problem:** `image/draw` and `image/color` are **not supported** in TinyGo. The `image` package imports but the drawing operations that boards use to compose frames are not available.

**Solution:** TinyGo provides `tinygo.org/x/drivers/pixel` — a generic image buffer package designed for embedded displays. It supports:

- `Image[T]` generic buffer with pixel types like `RGB565BE`, `RGB444BE`, `Grayscale2bit`
- `Set()`/`Get()` pixel operations
- `FillSolidColor()`
- `RawBuffer()` for direct display writes

The display backend already exists: `tinygo.org/x/drivers/hub75` provides a HUB75 LED matrix driver that uses SPI. It has `SetPixel()`, `ClearDisplay()`, `Display()`, and `FlushDisplay()` methods.

**Impact:** The Display interface would change from `Render(image.Image)` to something like `Render(pixel.Image[pixel.RGB565BE])`. Every board's `Render()` method would need to return the TinyGo pixel type instead of `image.Image`.

#### 3. Logging: `log/slog` → `println` or Custom Logger

**Problem:** `log/slog` is **not supported** in TinyGo.

**Solution:** Replace all `slog.Info/Debug/Warn/Error` calls with `println()` or a simple custom logger that writes to UART via TinyGo's `machine.UART0`.

**Impact:** Low effort — mechanical replacement. The logging is already optional/debug-only.

#### 4. Signal Handling: `os/signal` → Timer-Based Shutdown

**Problem:** `os/signal` is **not supported** in TinyGo.

**Solution:** For an embedded device, graceful shutdown via SIGINT doesn't apply. Replace the signal handler with a simple flag or remove it entirely.

**Impact:** Trivial — the signal handling in udb.go is just 5 lines.

#### 5. Context: Partially Supported

**Status:** `context` **imports** in TinyGo but tests fail. Basic operations (`WithCancel`, `Done`, `err`) work for simple use cases. The scheduler's context-based cancellation pattern should work.

**Impact:** Likely no changes needed, but may need testing.

#### 6. Plugin System: Major Simplification

**Problem:** The current plugin system relies on:

- External module imports via blank imports
- `init()` registration in external packages
- `json.RawMessage` for config (needs `encoding/json`)
- `image.Image` return types from boards

**Solution for udb-lite:**

- **Bake everything in** — no external plugins. All boards and datasources live in the same binary.
- **Simplified registration** — keep the `init()` pattern but with a local registry.
- **Typed config** — replace `json.RawMessage` with compile-time struct literals.
- **Pixel-based rendering** — boards return `pixel.Image` instead of `image.Image`.

**Impact:** High effort for the plugin library, but the udb-lite version would be much simpler.

---

## ESP32-P4: The Aspirational Target

The **ESP32-P4** is the most interesting candidate on paper:

- Dual-core RISC-V at 400 MHz
- 768 KB on-chip SRAM
- Up to 32 MB PSRAM in-package
- MIPI-DSI display interface (native display connectivity)
- Hardware H.264 encoder/decoder

However, TinyGo has only flashing support for P4, not a full target. Even if it did, the application would need to be pure TinyGo (no CGO, no GLFW, no standard library packages that depend on OS features).

**Recommendation:** Target the **ESP32-S3** first. It has full TinyGo support with WiFi, 512 KB SRAM + up to 8 MB PSRAM, and the HUB75 driver works via SPI. The P4 is the aspirational target once TinyGo adds a proper target.

---

## No OS Needed: How Flashing Works

TinyGo programs run **bare metal** on FreeRTOS-like task scheduling built into the TinyGo runtime. You don't need an OS:

1. Write your Go program
2. Compile with `tinygo build -target=esp32-s3`
3. Flash with `tinygo flash -target=esp32-s3 ./udb-lite`

TinyGo handles:

- Memory map and clock configuration
- A minimal cooperative goroutine scheduler
- Garbage collection (mark-and-sweep, optimized for constrained memory)
- Peripheral drivers via the `machine` package

The binary is a raw firmware image — no bootloader, no OS, just your code running directly on the chip.

---

## Estimated Memory Footprint for udb-lite

| Component | Estimated Flash | Estimated RAM |
|---|---|---|
| TinyGo runtime + GC | ~100-200 KB | ~50-100 KB |
| HUB75 driver + pixel package | ~20-40 KB | ~10-20 KB |
| Config parsing (manual) | ~5-10 KB | ~1 KB |
| Scheduler | ~5-10 KB | ~2 KB |
| 1-2 simple boards (clock, static image) | ~20-50 KB | ~10-20 KB |
| Image buffer (64×32 RGB565) | — | ~40 KB |
| **Total estimated** | **~200-350 KB** | **~120-170 KB** |

An ESP32-S3 with 4 MB flash and 512 KB SRAM + 2 MB PSRAM would comfortably fit this. The image buffer is the biggest RAM consumer and could be placed in PSRAM.

---

## Roadmap to Build udb-lite

1. Create a new module `udb-lite` that doesn't depend on any existing udb code
2. Port the Display interface to use `tinygo.org/x/drivers/pixel`
3. Write the HUB75 backend wrapping `tinygo.org/x/drivers/hub75`
4. Replace config with compile-time constants or a simple embedded parser
5. Port 1-2 boards — a digital clock and a static image would be good starters
6. Replace slog with UART-based println logging
7. Simplify the scheduler — keep the core loop, remove context if needed
8. Test on ESP32-S3 first, then target ESP32-P4 when TinyGo supports it

The existing udb-core architecture is a great blueprint, but udb-lite would be a ground-up rewrite targeting TinyGo's constraints — not a port of the existing code.

---

## Bottom Line

**udb-lite is feasible** on an ESP32-S3 (and eventually ESP32-P4) using TinyGo. The core concepts — boards, datasources, a render loop, and a display driver — all translate. The main work is replacing `encoding/json`, `image/draw`, `log/slog`, and the plugin system with TinyGo-compatible alternatives. The TinyGo ecosystem already provides the HUB75 driver and pixel image package, which are the two hardest pieces.

The result would be a much simpler, more focused system — no dynamic plugins, no JSON config, no reflection — but it would still deliver the core udb experience: rotating boards that render content to an LED matrix.

---

## Coexistence Strategy: How udb-lite and udb-core Can Coexist

A natural question is whether udb-lite must be a completely separate project, or whether it could share code with udb-core in the same repository.

### Why They Cannot Share a Go Module

**udb-lite must be a separate Go module.** Here's why the obvious approaches don't work:

#### Build Tags Don't Help

Go's build constraints (`//go:build`) can gate files by OS, architecture, compiler, or custom tags. However:

- TinyGo satisfies the `gc` build tag just like standard Go — there's no built-in `tinygo` tag to distinguish them.
- You could use a custom tag like `//go:build tinygo`, but **you cannot conditionally import packages** in Go. If a file imports `encoding/json`, that import is evaluated regardless of build tags on that file.
- The incompatible dependencies are woven throughout every package: config uses `encoding/json`, display uses `image.Image`, plugins import an external module, and `log/slog` appears in nearly every file.

#### The Dependency Graph is Too Deep

Even if you could gate individual files, the dependency chain means:

- `scheduler.go` imports `plugins` → which imports `udb-plugin-library` → which imports `encoding/json`
- `display.go` uses `image.Image` from the standard library
- `config.go` uses `encoding/json` directly
- `udb.go` uses `os/signal` and `log/slog`

To make udb-core compile with TinyGo, you'd need to rewrite every single package — which is exactly what udb-lite is.

### Three Coexistence Options

#### Option 1: Separate Repository (Recommended)

**Structure:**
```
udb-core/          ← full-featured, standard Go, CGO deps
udb-lite/          ← separate repo, TinyGo, no external deps
```

**Pros:**
- Clean separation: each project has its own `go.mod`, dependencies, and build toolchain
- No risk of accidentally pulling TinyGo-incompatible code into udb-core or vice versa
- Independent versioning and release cycles
- udb-lite can evolve without being constrained by udb-core's API

**Cons:**
- No shared code — the scheduler loop and registration pattern would be duplicated
- Documentation about the relationship needs to live in both repos

#### Option 2: Same Repository, Separate Modules

**Structure:**
```
udb-core/
  go.mod           ← standard Go module
  internal/        ← udb-core packages
  udb.go
  lite/
    go.mod         ← separate TinyGo module
    main.go
    display.go
    scheduler.go
```

**Pros:**
- Both projects live in one repository, making it easy to see the relationship
- Shared documentation and experiments folder
- Git history shows both projects evolving together

**Cons:**
- Go's module system doesn't allow nested `go.mod` files in the same directory tree well — tools like `go get` and IDEs can be confused
- The `lite/` module would still be a completely independent codebase with no shared packages
- Risk of accidental cross-imports between modules

#### Option 3: Shared Interface Package via Build Tags

**Structure:**
```
udb-core/
  go.mod
  internal/
    display/
      display.go        //go:build !tinygo  ← uses image.Image
      display_tinygo.go //go:build tinygo   ← uses pixel.Image
```

**Pros:**
- Theoretically allows sharing the scheduler and registration logic

**Cons:**
- **Doesn't work in practice** because Go doesn't support conditional imports
- The scheduler imports the display package, which would need to conditionally import either `image` or `tinygo.org/x/drivers/pixel` — impossible in Go
- The plugin system's external module dependency cannot be gated
- Would require maintaining two parallel implementations of every interface

### Recommendation: Option 1 with Cross-References

**udb-lite should be a separate repository** that documents its relationship to udb-core. The two projects share a conceptual architecture (boards, datasources, scheduler, display) but have fundamentally different implementations.

The relationship is similar to how [React](https://reactjs.org/) and [React Native](https://reactnative.dev/) coexist: same concepts, different runtimes, separate codebases. Or how [Go](https://go.dev/) and [TinyGo](https://tinygo.org/) themselves coexist: same language, different compilers, different standard library support.

### What Could Be Shared

While the code cannot be shared, these artifacts should be coordinated:

| Shared | How |
|---|---|
| **Conceptual architecture** | Both use boards, datasources, scheduler, display |
| **Board rendering logic** | A clock board's time-formatting logic could be copy-pasted |
| **Documentation** | Cross-references between the two projects' docs |
| **Experiments folder** | This document lives in udb-core but applies to both |
| **Testing approach** | Both benefit from the same test strategies for display rendering |

### Repository Naming

If udb-lite becomes a real project, consider:

- `udb-lite` — simple and clear
- `udb-esp32` — emphasizes the target platform
- `udb-embedded` — broader scope if targeting other embedded platforms

---

## References

- [TinyGo ESP32 targets](https://tinygo.org/docs/reference/microcontrollers/esp32/)
- [tinygo.org/x/drivers/hub75](https://pkg.go.dev/tinygo.org/x/drivers/hub75)
- [tinygo.org/x/drivers/pixel](https://pkg.go.dev/tinygo.org/x/drivers/pixel)
- [TinyGo supported packages](https://tinygo.org/docs/reference/lang-support/stdlib/)
