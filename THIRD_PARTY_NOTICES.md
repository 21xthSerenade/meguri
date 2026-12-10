# Third-Party Notices

Meguri is original code written from scratch for this project. Some of its
design ideas — the multi-provider router, the Smart 3-tier fallback
(Subscription → Cheap → Free), Smart Combos, multi-account Round Robin,
the Format Translator, real-time quota tracking, and the RTK Token Saver —
are adapted from 9Router, which is MIT-licensed. Meguri does not copy
9Router's code, UI, name, or logo; the adaptation is in the concepts and
in the way providers, quota, and fallback are organised, re-implemented
in Go for Meguri. Code that follows a 9Router pattern is marked with a
comment such as `Adapted from 9Router (MIT), adapted to Go for Meguri`.

The MIT licence covers 9Router's gateway code. It does **not** cover
provider Terms of Service: proxying a subscription login (for example
Antigravity, Copilot, or Kiro traffic through the optional MITM Bridge)
can violate a provider's terms and get an account banned. Those features
are optional and OFF by default in Meguri, with a clear Risk Notice.

## 9Router

- Project: 9Router — FREE AI Router & Token Saver
- Author: decolua
- Repository: https://github.com/decolua/9router
- Website: https://9router.com/
- Version referenced: v0.5.123 (and later 0.5.x releases)
- Licence: MIT License

```
MIT License

Copyright (c) 2024-2026 decolua and contributors

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## Simple Icons

Provider brand logos vendored into the repo come from Simple Icons
(https://simpleicons.org/), released under CC0 1.0 Universal. Each logo
file keeps its source attribution in `assets/provider-logos/SOURCES.md`
(dashboard) and in the provider registry.

## mDNS discovery (zeroconf, miekg/dns, cenkalti/backoff)

LAN discovery (C27, v0.3.1, `internal/mdns`) uses these Go modules,
all vendored through `go.mod` (not copied into the repo):

- github.com/grandcat/zeroconf v1.0.0 — mDNS / DNS-SD client and
  server. Repository: https://github.com/grandcat/zeroconf.
  Licence: MIT License (copyright the zeroconf authors; see the
  module's LICENSE file).
- github.com/miekg/dns v1.1.27 — DNS message library used by
  zeroconf. Repository: https://github.com/miekg/dns. Licence:
  BSD 3-Clause (copyright Miek Gieben and contributors).
- github.com/cenkalti/backoff v2.2.1 — retry backoff used by
  zeroconf. Repository: https://github.com/cenkalti/backoff.
  Licence: MIT License.
