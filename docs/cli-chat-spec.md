# Spek: Meguri Chat CLI (Terminal Chat)

> Status: ✅ BUILT — v0.2.0, dibangun 2026-12-01 (spek Revisi 1 disetujui Arief 2026-12-01 08:02 WIB). Commit pertama 8f785de, commit terakhir di bawah.
> **v0.2.1 merevisi spek ini** (lihat `docs/spec-v021-clean-oauth.md` §3c, disetujui
> Arief 2026-12-01 10:22 WIB): footer pindah dari bawah ke ATAS jadi status bar
> yang nempel (DECSTBM scroll region), splash banner di first-open, label
> `You`/`Meguri` + divider + hanging indent, dan popup yang menutup bersih.
> Catatan di bawah ini tetap apa adanya (sejarah v0.2.0), jangan ditulis ulang.
> Versi target: v0.2.0 (naik dari v0.1.0 karena ini fitur baru).
> Referensi: 9router v0.5.123 (menu pilihannya), OpenCode (gaya ngobrol di terminal).
> Aturan: kode sendiri dari nol, bukan copy-paste 9router/OpenCode. Struktur rapi, no spaghetti code.
>
> Catatan build (penyimpangan dari spek, disengaja):
> - Footer = redraw sederhana setelah tiap pertukaran pesan, bukan DECSTBM sticky footer (§6a sendiri menyebut "redraw tiap selesai kirim/terima") — lebih tahan di Termux/pipe.
> - Header statis (model yang dipilih); model konkret yang melayani tidak ditulis ulang ke header, terlihat di dashboard halaman Requests.
> - `meguri chat` langsung (tanpa menu) keluar ke shell saat /exit; hanya alur menu yang kembali ke menu server-running.
> - One-shot stateless (tanpa history read/write).
> - Stop WebUI / Exit hanya mematikan server yang dimulai menu ini; server eksternal yang sudah jalan dibiarkan.
> - Cost di footer hanya muncul kalau session cost > 0 (minimal satu balasan ber-harga).
> - §15 masih terbuka: one-shot auto-start ON; Exit = sama seperti Stop WebUI (default spek).
>
> Bug yang ketemu saat live test (sudah diperbaiki, commit terpisah):
> - Session id tadinya per detik — /reset dalam detik yang sama bisa gabung lagi sama chat lama saat resume. Sekarang ada suffix acak.
> - Server yang di-auto-start mati kena SIGHUP saat terminal/menu yang memulainya ditutup. Sekarang server di-detach ke session sendiri (Setsid di Unix).
> - OpenBrowser tadinya pakai cmd.Start() — xdg-open gagal (exit 3, tidak ada browser) tapi tetap dianggap sukses, jadi URL tidak pernah di-print. Sekarang pakai cmd.Run().

## §1. Tujuan

Meguri sekarang cuma bisa dipakai lewat Web UI di localhost. Spek ini nambahin **Terminal Chat**: ngobrol sama AI langsung dari terminal (Termux di HP, atau terminal laptop), kayak OpenCode — tapi ngobrolnya tetap lewat server Meguri yang sama, jadi semua provider, key, model, dan hitungan token yang udah dikonek di Web UI langsung kepakai tanpa setting ulang.

## §2. Keputusan yang sudah dikunci

1. **Satu binary.** CLI nempel di dalam binary Meguri yang sama. Nggak ada file kedua.
2. **Hybrid: menu + subcommand.** `meguri` tanpa argumen munculin menu pilih (ala 9router). Subcommand juga bisa langsung: `meguri serve`, `meguri chat`.
3. **Web UI tetap jalan di localhost** (default `:8080`, dari `meguri.yaml`). CLI chat itu klien yang ngomong ke server itu, bukan server kedua.
4. **Model bebas dipilih** di CLI: alias (`auto`/`fast`/`smart`) atau nama model konkret. Yang free tetap masuk selama key-nya punya jatah free.
5. **Bahasa: full English** untuk semua teks menu, prompt, dan pesan CLI (pasar global; konsisten sama dashboard yang sudah Inggris).
6. **Navigasi pakai arrow key** di mana-mana: menu pilih maupun di dalam chat. Ketik `/` di chat langsung munculin list command yang bisa dipilih pakai arrow (§6b).
7. **Footer permanen di bawah layar chat**: kiri nama "Meguri Chat", kanan total token + est. cost sesi ini. Token/cost **tidak** tampil di dalam aliran chat (§6a).
8. **Menu berubah sesuai state server** (stateful): menu awal beda dengan menu saat server sudah jalan (§3a). Pilih Terminal Chat = server nyala + browser kebuka ke dashboard + terminal jalanin chat.
9. **Histori chat ke-save otomatis** (write-through, tiap pesan langsung ditulis ke file) — selamat dari exit maupun crash. Pas balik ke Meguri Chat, muncul prompt: lanjut chat terakhir atau mulai baru (§6c).
10. **Diskusi dulu, spek dulu, baru bangun.** (Keputusan ini.)

## §3. Cara jalanin

### 3a. Menu (ketik `meguri` doang)

**Menu awal (server belum jalan):**

```
========================================
 Meguri AI Router (v0.2.0)
 Server: http://localhost:8080
========================================
★ Web UI (Open in Browser)
☆ Terminal Chat (Interactive CLI)
☆ Run in Background
☆ Exit
```

- **Web UI**: nyalain server, buka dashboard di browser. Setelah itu tampilan terminal **berubah** jadi menu server-jalan (lihat bawah) — user bisa balik ke terminal kapan aja buat pilih langkah berikut.
- **Terminal Chat**: server dinyalain (kalau belum jalan, §5), browser **otomatis kebuka** ke dashboard, terminal masuk layar chat (§6). Jadi user bisa liat dashboard dulu, terus balik ke terminal buat mulai chat.
- **Run in Background**: nyalain server aja di belakang layar, balik ke prompt.
- **Exit**: keluar.

**Menu server-jalan (server sudah nyala — muncul setelah pilih Web UI, atau setelah keluar dari Meguri Chat):**

```
========================================
 Meguri AI Router (v0.2.0)
 Server: http://localhost:8080 — running
 Providers: 4 · Requests today: 6 · Tokens today: 300
========================================
★ Open Meguri Chat
☆ Stop WebUI
☆ Hide in Background
☆ Exit
```

- **Open Meguri Chat**: masuk layar chat (§6). Browser tetap kebuka seperti sebelumnya (nggak dibuka ulang).
- **Stop WebUI**: matiin server (kill localhost), bersihin layar terminal, keluar dari Meguri. Ketik `meguri` lagi → balik ke menu awal.
- **Hide in Background**: server tetap jalan, balik ke prompt shell (sama kayak Run in Background).
- **Exit**: sama kayak Stop WebUI — matiin server, bersihin terminal, keluar. (Bedanya sama Stop WebUI cuma label; perilakunya sama. Kalau Arief mau Exit tanpa matiin server, lihat §15.)
- **Ctrl+C** di menu mana pun = keluar (server yang Meguri nyalain ikut dimatiin, kayak Exit).

Navigasi menu: **arrow atas/bawah + Enter** (utama). Fallback: ketik nomor 1–4 + Enter (selalu jalan di Termux).

### 3b. Subcommand (langsung, tanpa menu)

| Perintah | Artinya |
|---|---|
| `meguri` | Menu (§3a) |
| `meguri serve` | Langsung nyalain server + Web UI (perilaku v0.1.0 sekarang) |
| `meguri chat` | Langsung masuk Terminal Chat (server auto-start kalau belum jalan) |
| `meguri chat -m <model>` | Chat dengan model itu dari awal (alias atau konkret, mis. `-m auto`, `-m gemini-3.8-flash`) |
| `meguri chat "pertanyaan..."` | One-shot: jawab sekali lalu keluar (§7) |
| `meguri chat -m <model> "pertanyaan..."` | One-shot dengan model tertentu |
| `meguri -version` | Print versi, keluar (sudah ada) |
| `meguri -config <file>` | Pakai config lain (sudah ada, tetap jalan buat semua mode) |

Flag lama `-config`, `-listen`, `-version` tetap jalan. `meguri serve` menerima flag yang sama.

### 3c. Install

Satu file binary Go, tanpa npm/Node. Download dari GitHub Releases (nanti), taruh di PATH, ketik `meguri`. Di Termux (Android ARM64) juga satu file yang sama — build `linux/arm64` wajib ada di release.

## §4. Arsitektur: CLI = klien HTTP, bukan server kedua

```
┌──────────────┐   HTTP localhost:8080    ┌──────────────────┐
│ meguri chat  │ ───────────────────────▶ │ meguri serve     │
│ (REPL / CLI) │  POST /v1/chat/completions│ (server + Web UI)│
│              │  GET  /v1/models         │  router → provider│
└──────────────┘                          └──────────────────┘
```

- CLI **tidak pernah** manggil provider langsung dan **tidak pernah** baca API key. Semua routing, failover, key rotation, dan hitungan token tetap di server.
- CLI cuma butuh dua endpoint yang **sudah ada**: `POST /v1/chat/completions` (streaming SSE) dan `GET /v1/models` (daftar model hasil discovery).
- Karena lewat server yang sama, obrolan di CLI otomatis kecatet di halaman Requests Web UI + token usage + estimasi cost. Nggak ada state ganda.
- Nggak bentrok: cuma ada **satu** server di satu port. CLI dan Web UI cuma dua klien yang berbeda.

## §5. Auto-start server + buka browser

- `meguri chat` pertama ngecek `GET /v1/models` ke alamat server dari config (`listen`, default `:8080` → `http://localhost:8080`).
- Kalau nyambung → langsung pakai server itu.
- Kalau nggak nyambung → CLI spawn `meguri serve` (binary yang sama, config yang sama) sebagai proses background, lalu polling sampai server jawab (timeout ~10 detik).
- Kalau server gagal nyala → pesan error yang jelas di terminal ("server gagal nyala, cek ..."), CLI keluar. Jangan diam-diam gagal.
- **Buka browser (best-effort):** pas pilih Terminal Chat atau Web UI dari menu, Meguri coba buka `http://localhost:8080/` di browser default (`xdg-open` / `open` / `termux-open-url`). Kalau gagal (mis. di Termux tanpa browser), **jangan error** — cukup print URL-nya dan lanjut. User buka manual.
- Kalau chat ditutup (`/exit` / Ctrl+C / Ctrl+D), server yang di-auto-start **tetap jalan** (kayak "Hide to Tray" di 9router). Layar balik ke **menu server-jalan** (§3a) — dari situ user bisa Open Meguri Chat lagi, atau Stop WebUI / Exit buat matiin server.
- Kalau server sudah jalan duluan (punya user sendiri), CLI nggak ngapa-ngapain ke server itu pas keluar.

## §6. Terminal Chat (REPL interaktif)

### 6a. Layar

```
Meguri Chat — model: auto (groq · openai/gpt-oss-120b)
Type / for commands. Ctrl+C or /exit to quit.
────────────────────────────────────────────
you › jelasin failover meguri dong
meguri › (jawaban ngalir streaming di sini…)
you › _
────────────────────────────────────────────
Meguri Chat                    150 tokens · est. $0.00005
```

- Prompt `you ›` dan `meguri ›` (tanda `›`, bukan `>` biar gampang dibedain dari shell).
- Jawaban **streaming**: token muncul sambil jalan, bukan nunggu selesai (pakai SSE yang sudah ada).
- **Footer permanen** di baris bawah layar: kiri `Meguri Chat`, kanan total sesi ini — `N tokens · est. $X`. Cost cuma muncul kalau modelnya ada di tabel `prices` config; kalau nggak ada, kanan cuma `N tokens`. Footer update tiap jawaban selesai. **Nggak ada** baris token/cost di dalam aliran chat — chatnya bersih.
- Error dari upstream (mis. semua provider gagal): tampil sebagai satu baris error yang jelas, obrolan tetap bisa lanjut (nggak keluar paksa).
- Footer nempel di bawah pakai trik ANSI sederhana (redraw baris status tiap selesai kirim/terima). Tanpa library TUI berat — tetap stdlib aja, biar jalan mulus di Termux.

### 6b. Perintah + autocomplete `/`

Ketik `/` di prompt → **langsung muncul list command** di atas prompt, bisa dipilih pakai **arrow atas/bawah + Enter** (atau lanjut ketik buat filter, mis. `/mo` → tinggal `model`). Esc menutup list tanpa milih.

| Command | Artinya |
|---|---|
| `/model` | Lihat + ganti model. |
| `/reset` | Obrolan baru (histori sesi ini diarsip, mulai kosong — §6c). |
| `/help` | Daftar perintah. |
| `/usage` | Token hari ini (total + per provider), dari server. Beda sama footer: footer = sesi chat ini, `/usage` = hari ini. |
| `/exit` | Keluar dari chat → balik ke menu server-jalan (§3a). |

**Submenu `/model`:** pas pilih `model` dari list, muncul list model — urutannya: **alias dulu di atas** (`Auto`, `Fast`, `Smart`), baru di bawahnya model konkret yang tersedia, dikelompokin per provider. Arrow + Enter buat milih, Esc buat batal. Model yang diketik manual (bukan dari list) tetap diterima kalau namanya ada di `GET /v1/models`. Model aktif tampil di header layar.

- Input kosong (Enter doang) diabaikan. Ctrl+C sekali = keluar dari chat (balik ke menu server-jalan, §5).
- Warna: minimal aja (header + prompt amber, kayak dashboard). Tanpa library TUI berat.

### 6c. Histori chat ke-save + resume prompt

- **Write-through:** tiap pesan user + tiap jawaban AI langsung ditulis ke file begitu selesai — bukan cuma pas exit. Jadi kalau server crash / terminal ketutup mendadak, nggak ada yang hilang.
- File: `data/meguri-chats.jsonl` (satu baris JSON per pesan: sesi, waktu, role, model, isi). Lokal aja, satu folder sama `meguri-state.json` (sudah gitignored). **Nggak pernah** dikirim ke mana-mana.
- **Resume prompt:** pas masuk Meguri Chat dan ada sesi terakhir yang tersimpan, muncul pilihan (arrow + Enter):
  ```
  Last chat found (today 07:12, 14 messages, model auto).
  › Continue last chat
   Start new chat
  ```
  - **Continue last chat**: histori dimuat lagi, footer token lanjut dari angka sesi itu.
  - **Start new chat**: sesi lama tetap tersimpan di file (nggak dihapus), sesi baru mulai kosong.
- v1 cuma nyimpen **satu sesi terakhir** buat resume. Daftar banyak sesi lama (pilih-pilih sesi) = nanti, di luar scope.
- `/reset` = arsip sesi ini (tetap di file), mulai sesi baru yang kosong.

## §7. One-shot mode

- `meguri chat "pertanyaan"` → kirim sekali, jawaban streaming, lalu keluar (exit code 0).
- Berguna buat script dan buat ngetes cepat. Output murni jawaban (tanpa header/footer interaktif), kecuali error.
- `meguri chat -m <model> "..."` → one-shot dengan model itu.
- One-shot **auto-start server tetap jalan** (§5) — biar `meguri chat "x"` langsung bisa dipakai tanpa nyalain server dulu. (Kalau Arief mau beda, lihat §15.)

## §8. Pemilihan model (+ yang free)

- Daftar model diambil dari `GET /v1/models` server — itu hasil discovery langsung dari provider (§ model discovery v0.1.0). Jadi daftarnya selalu sama dengan yang tampil di Web UI.
- Nggak ada perlakuan khusus buat "free": model dari key free-tier (mis. Gemini/Groq free tier) muncul di daftar kayak model lain, tinggal dipilih. Yang nentuin bisa dipakai atau nggak adalah key + subscription di config — CLI nggak usah tahu.
- Free via login OAuth (tanpa API key, kayak Gemini CLI) **bukan** bagian dari spek ini — itu provider baru, di luar scope v1.
- Kalau model yang dipilih nggak ada di daftar (salah ketik / sudah pensiun), CLI bilang modelnya nggak ketemu + kasih daftar yang mirip, jangan langsung error mentah dari server.

## §9. Menu utama (tampilan)

- Ikutin bentuk 9router tapi **bukan** carbon copy: teks dan layout sendiri, warna amber/gold Meguri (sama kayak dashboard), tanpa logo orang lain.
- Header selalu nunjukin versi + alamat server dari config; menu server-jalan nunjukin juga status + ringkasan pemakaian hari ini (§3a).
- Menu harus jalan di Termux: navigasi **arrow** (utama), nomor 1–4 selalu bisa sebagai fallback.
- Bahasa: **English** (§2.5).

## §10. Struktur kode (no spaghetti code)

Paket baru `internal/cli/` — satu file per urusan, CLI nggak nyentuh router/provider/store langsung:

| File | Isi |
|---|---|
| `internal/cli/client.go` | HTTP client ke server: `GET /v1/models`, `POST /v1/chat/completions` (SSE parsing), tipe request/response. Satu-satunya tempat yang tahu soal HTTP. |
| `internal/cli/repl.go` | Loop REPL: baca input, kirim chat, print streaming, footer status bar, perintah `/...` + popup autocomplete. |
| `internal/cli/input.go` | Baca tombol mentah: arrow key (escape sequence), Enter, Esc, Ctrl+C/Ctrl+D. Satu-satunya tempat yang tahu soal byte terminal. |
| `internal/cli/menu.go` | Menu pilih (§3a): menu awal + menu server-jalan, render + baca pilihan (arrow/nomor). |
| `internal/cli/autostart.go` | Cek server hidup/mati, spawn `meguri serve` di background, polling sampai siap, buka browser (best-effort). |
| `internal/cli/history.go` | Simpan/baca histori chat (`data/meguri-chats.jsonl`): tulis tiap pesan, muat sesi terakhir, resume prompt. |
| `internal/cli/chat.go` | Orkestrasi `chat`: load config → tentuin alamat server → auto-start → resume prompt → buka REPL / one-shot. |

- `cmd/meguri/main.go` jadi dispatcher tipis: parse subcommand (`serve` / `chat` / tanpa argumen / `-version`), terus panggil `internal/cli` atau kode server yang sudah ada. Logika server yang ada **tidak diubah** — cuma dipindah ke fungsi `runServe()` biar bisa dipanggil dari menu/autostart.
- Aturan: nambah mode baru = nambah file di `internal/cli/`, bukan numpuk di `main.go`. Test per file (lihat §14).

## §11. Config

- **Nggak ada config baru.** CLI pakai `meguri.yaml` yang sama (alamat server dari `listen`, daftar model dari discovery server).
- Histori chat di `data/meguri-chats.jsonl` — lokal, gitignored (satu folder sama state file).
- Kalau `meguri.yaml` nggak ada, CLI error dengan pesan yang sama kayak server sekarang ("copy configs/meguri.example.yaml ...").

## §12. Error handling

| Situasi | Perilaku |
|---|---|
| Server mati + auto-start gagal | Pesan jelas + keluar (exit code 1). |
| Browser gagal kebuka | Print URL-nya, lanjut seperti biasa. Bukan error. |
| Model nggak ketemu | Bilang nggak ketemu + tawarin daftar yang mirip. Jangan lempar JSON error mentah. |
| Upstream gagal semua (502 dari server) | Tampil satu baris error, sesi tetap jalan, bisa coba lagi. |
| Stream putus di tengah | Tampil teks yang sudah diterima + baris "(stream interrupted)". Pesan yang sudah diterima tetap ke-save. |
| Server crash di tengah chat | Pesan yang sudah ke-save tetap ada (write-through, §6c). Pas balik, resume prompt muncul. |
| Ctrl+C / Ctrl+D | Keluar dari chat → menu server-jalan (§5). Ctrl+C di menu = keluar + matiin server. |
| Config nggak ada / rusak | Pesan yang sama kayak server sekarang. |

## §13. Termux & build

- Harus jalan di Termux Android: tanpa dependency aneh, tanpa library TUI berat, input/output polos + ANSI secukupnya. Arrow key + popup `/` wajib dites di Termux beneran, bukan cuma di VM.
- Build target wajib: `linux/amd64`, `linux/arm64` (Termux), `darwin/arm64`, `darwin/amd64`, `windows/amd64`. Satu binary per target, `go build` biasa (GoReleaser masih nanti, di luar scope).
- `meguri -version` print `meguri 0.2.0`.

## §14. Testing & verifikasi (sebelum dibilang selesai)

1. `go build ./...`, `go vet ./...`, `go test ./...`, gofmt — semua hijau.
2. Unit test: client lawan `httptest` server (stream SSE + error), parsing perintah `/model`/`/reset`/`/exit`/`/help`, deteksi server hidup/mati, menu (pilih nomor + simulasi arrow key), history (tulis → muat → resume), footer (total token/cost sesi).
3. Live vs mock upstream (kayak v4): server + `meguri chat` beneran — REPL scripted (stdin di-pipe), cek jawaban streaming masuk + footer update + `/model` ganti model + `/reset` + resume prompt muncul pas masuk lagi.
4. Live vs key Groq asli (transien, kayak tes 2026-11-30): `meguri chat -m auto "Hello!"` → HTTP 200, jawaban beneran, token kecatet di Web UI Requests.
5. Auto-start: matiin server → `meguri chat` → server nyala sendiri → chat jalan; keluar chat → balik ke menu server-jalan, server tetap jalan.
6. Menu: scripted pilih tiap item di menu awal + menu server-jalan (Web UI / Terminal Chat / Stop WebUI / Hide / Exit) — jalan tanpa hang; Stop WebUI beneran matiin server + bersihin terminal.
7. Commit kecil satu-satu ke `master`, kayak biasa. README + example config diupdate (cara pakai CLI).

## §15. Pertanyaan buat Arief (sisa)

1. **One-shot auto-start server?** (§7) — `meguri chat "x"` nyalain server sendiri kalau mati (nyaman), atau harus server jalan dulu (lebih eksplisit)?
2. **Exit di menu server-jalan**: sekarang Exit = matiin server (sama kayak Stop WebUI). Mau dibedain — Exit cuma keluar dari Meguri tapi server tetap jalan di background — atau tetap sama?

> Sudah dijawab di Revisi 1: bahasa full English (§2.5); histori ke-save + resume prompt (§6c); footer token/cost di kanan bawah, bukan di chat (§6a).
