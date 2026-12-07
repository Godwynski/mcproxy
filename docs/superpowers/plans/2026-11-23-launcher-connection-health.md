# Launcher Connection Health Implementation Plan

**Goal** Make World Launcher joins easier to diagnose and avoid repeated ADB bridge work.

**Scope** Roadmap items 01, 03, and 12 for the existing Windows and MuMu launcher.

1. Add ADB boundary tests for overlapping repairs, overlap between the watchdog and launcher routes, a canceled caller, and retry after a failed repair. Keep one operation in flight on the device and return the same result to concurrent callers repairing the same port.
2. Add ADB boundary tests for shared health observations, cache expiry, repair invalidation, and port isolation. Share a five-second snapshot of ADB status, TCP reverse, and UDP relay. Start the expiry window when the probe completes. Keep partial observations out of the cache during repair.
3. Extend the existing loopback health response with named connection stages and the bridge observation time. Exercise healthy, degraded, idle, unauthorized-host, and disabled-device cases with real HTTP handlers. Report sign-in problems only when the proxy observes an authentication error.
4. Add a collapsible connection doctor next to the existing launch controls. Render each stage with its state and recovery guidance. Exercise the rendered states in Brave against an isolated launcher fixture.
5. Run the full Go suite, targeted race checks, Go vet and build, and the pack tests and typecheck. Build a staged Windows executable separately from the running proxy.
