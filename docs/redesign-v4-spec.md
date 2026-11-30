# Meguri Dashboard v4 — Spek Redesign

**Status:** BUILT 2026-12-01 — v4 dibangun dan diverifikasi live (mock upstream + placeholder keys) lalu di-push ke master. Semua halaman di-screenshot desktop 1280×900 dan phone 390×844 di `~/workspace/meguri-ui-v4-2026-12-01/`, tanpa JS error. Selama verifikasi ditemukan dan diperbaiki satu bug lama (deadlock `cfgMu` saat add/remove key — `mutateConfig` memegang lock sambil memanggil `reload` → `SetConfig`) plus dua perbaikan kecil UI (modal key tidak menutup saat pindah halaman; URL endpoint terpotong di layar phone; label "Auto-refresh" terpotong di Quota).
**Tanggal:** 30 November 2026
**Penulis:** Hoshilily
**Acuan:** screenshot 9router v0.5.123 dari Arief (localhost:20128/dashboard, 10 foto, 30 Nov 2026 18:33–18:35 WIB) + diskusi di chat.

## 1. Latar belakang

Meguri sudah di v3 (35 commit, 30 Nov 2026): sidebar + 7 halaman (Overview, Requests, Providers, Models, API Keys, Routing, Playground), tracking usage per model, token pools dari config, segmented bar per model, API Keys grid + modal.

Arief menunjukkan 9router sebagai referensi dan minta dashboard Meguri dirombak mengikuti 9router — **tapi bukan jiplakan** (plek ketiplek). Warna, tema, dan layout harus punya ide sendiri. Keputusan yang sudah dikunci di chat:

- Pakai **icon resmi** provider (bukan monogram huruf lagi).
- Halaman **Providers dibuat agak mirip 9router** (layout + isi dalamnya), tapi layout dimodifikasi lagi.
- **Diskusi dulu, jangan langsung bangun.** Dokumen ini adalah speknya.

## 2. Prinsip

1. **Kode dan aset orisinal.** Semua kode ditulis sendiri. Tidak ada kode, CSS, atau aset 9router yang dipakai. Fitur boleh terinspirasi sebagai konsep (analytics, provider grid, combos, quota tracker), tapi implementasi, nama, dan tampilan adalah milik Meguri.
2. **Tetap ringan.** Single binary Go + vanilla JS, tanpa framework frontend, tanpa build step. Dashboard tetap jalan offline di localhost (tidak hotlink gambar/icon dari internet).
3. **Mobile-first.** Arief membukanya dari HP. Dashboard harus enak di layar HP (390px), bukan cuma di desktop. 9router di HP Arief kelihatan sesak karena desktop-first — Meguri tidak boleh begitu.
4. **Tema dipertahankan.** Dark + aksen amber/gold Meguri dipertahankan (bukan oranye 9router). Layout dibikin lebih lega.
5. **Jujur soal data.** Provider tidak memberi tahu sisa kuota lewat API — limit token tetap dari config (`token_pools`). Estimasi biaya diberi label "estimasi, bukan tagihan sebenarnya".

## 3. Scope v4 (yang dibangun)

| # | Fitur | Keterangan |
|---|-------|-----------|
| 1 | Icon resmi provider | Semua halaman pakai logo asli provider (lihat §4) |
| 2 | Providers v4 | Grup seksi + kartu grid + halaman detail provider (lihat §5) |
| 3 | Overview jadi hub endpoint + metrik | Kartu endpoint + stat + matrix + per-model (lihat §6) |
| 4 | Usage & Analytics upgrade | Filter waktu, pisah input/output, estimasi cost, Top Models (lihat §7) |
| 5 | Combos | Halaman Routing jadi Combos; alias = combo strategi Fallback (lihat §8) |
| 6 | Halaman Quota | Daftar pool + hitung mundur reset + auto-refresh (lihat §9) |
| 7 | Halaman Connect | Panduan copy-paste nyolokin CLI ke Meguri (lihat §10) |
| 8 | Responsif mobile-first | Drawer di HP, tabel jadi kartu (lihat §11) |

## 4. Icon resmi provider

**Keputusan:** pakai logo asli tiap provider, bukan huruf monogram.

**Hasil pengecekan (30 Nov 2026, sebelum spek ini ditulis):**

- Simple Icons (koleksi icon brand, lisensi CC0 = bebas dipakai) **tidak lengkap**: hanya ada `Google Gemini` dan `Anthropic`. `Groq` dan `OpenAI` **tidak ada** di Simple Icons v16.39.0.
- Jadi sumber icon dicampur per provider, semuanya di-vendor sebagai file SVG di repo (tidak hotlink):

| Provider | Sumber icon | Lisensi / catatan |
|----------|-------------|-------------------|
| Groq | Wikimedia Commons — `File:Groq logo.svg` | Logo resmi, catat URL sumber |
| Gemini | Simple Icons — `googlegemini.svg` | CC0 |
| OpenAI | WorldVectorLogo — `openai-2.svg` (logo blossom resmi) | Catat URL sumber |
| Anthropic | Simple Icons — `anthropic.svg` | CC0 |

**Aturan implementasi:**

- File disimpan di `internal/ui/icons/{groq,gemini,openai,anthropic}.svg`, ikut ter-embed di binary (sama seperti UI sekarang, tetap offline).
- Icon di-inline sebagai SVG (bukan `<img>`), supaya warnanya bisa diatur untuk tema gelap. Tile provider: kotak rounded, warna latar mengikuti warna brand (Groq oranye, Gemini biru/ungu, OpenAI hitam/putih, Anthropic koral), icon putih/kontras di atasnya. Gemini yang multicolor memakai warna aslinya.
- File `internal/ui/icons/README.md` mencatat tiap icon: sumber URL, lisensi, tanggal diambil.
- **Fallback:** kalau satu icon tidak berhasil didapat dalam bentuk SVG yang bersih saat build, provider itu memakai monogram huruf sementara (tile seperti v3) — tidak boleh menghalangi rilis. Build agent wajib memverifikasi tiap icon tampil benar di screenshot.
- Provider baru di masa depan mengikuti pola yang sama: tambah satu file SVG + satu baris di README. Tidak ada perubahan router/server.

## 5. Providers v4 (fokus utama)

Mengikuti 9router (grup seksi + kartu grid + halaman detail), tapi layout dimodifikasi: kartu lebih lebar, ada mini bar token, aksen amber/gold, grid mobile-first.

### 5.1 Daftar provider — `#/providers`

- **Seksi berkelompok**, seperti 9router. v4 hanya punya satu seksi: **API Key Providers** (Groq, Gemini, OpenAI, Anthropic). Seksi hanya tampil kalau ada provider jenis itu — tidak ada seksi kosong.
- Config: tiap provider boleh punya `kind` (default `"api-key"`). Jenis `"oauth"` dan `"free-tier"` disiapkan untuk masa depan, **bukan** dibangun di v4 (lihat §12).
- **Kartu provider** (grid: 1 kolom di HP, 2 di tablet, 3–4 di desktop). Isi tiap kartu:
  - Icon resmi (kiri atas, tile 40px) + nama provider
  - Status: jumlah key + tipe, contoh `1 key · groq` / `Ready`
  - Statistik singkat hari ini: `3 req · 0 err · 90 tok`
  - Mini bar token: sisa agregat dari semua pool provider itu (kalau ada limit yang dikonfigurasi; kalau tidak ada, bar tidak tampil, hanya angka pemakaian)
  - Klik kartu → halaman detail provider.
- Tidak ada lagi daftar chip model raksasa di halaman ini (sudah dipindah ke halaman detail + halaman Models).

### 5.2 Halaman detail provider — `#/providers/<nama>`

Seperti halaman detail 9router (`/dashboard/providers/<nama>`), tapi dengan gaya Meguri:

- Header: icon resmi + nama + tipe + jumlah koneksi/key + tombol kembali ke Providers.
- **Risk notice hanya untuk provider jenis `oauth`** (masa depan): banner kuning "provider ini memakai sesi subscription/OAuth yang tidak resmi dilisensikan untuk proxy/router, akun bisa dibatasi/diblokir, pakai atas risiko sendiri" — meniru peringatan 9router. Tidak tampil untuk provider API-key.
- **Kartu Keys / Connections:** daftar key tersensor (preview `gsk-…-KEY`), tombol Remove per key, form tambah key (sama seperti modal v3, tapi sekarang di halaman detail; modal dari grid tetap boleh dipakai). Catatan round-robin: key baru ikut rotasi.
- **Available Models:** grid kecil model provider itu. Tiap item: nama model + tombol copy model id + token terpakai hari ini + tag pool (kalau ada). Ada tombol `Add Model`? Tidak di v4 — model diatur lewat config (tambah `models:` / discovery), bukan dari UI.
- **Usage provider itu:** request / error / token hari ini + sisa token (agregat pool) + mini bar.
- Rute baru di frontend saja (hash route); data dari endpoint yang sudah ada (`/api/providers`, `/api/model-usage`).

## 6. Overview jadi hub endpoint + metrik

9router mendarat di Endpoint & Key. Meguri mendarat di Overview, tapi Overview v4 jadi hub yang sama fungsinya:

- **Kartu Endpoint** (paling atas): `POST http://localhost:8080/v1/chat/completions` + `GET /v1/models`, tombol Copy per URL, status `listening on :8080 · 4 providers`.
- **Kunci lokal opsional (Create Key ala 9router): TIDAK masuk v4.** Endpoint Meguri saat ini terbuka di localhost tanpa auth. Menambah auth butuh keputusan sendiri (cara kerja key, penyimpanan, dampak ke pemakaian lokal) — dicatat sebagai keputusan masa depan, bukan dikerjakan diam-diam di v4.
- Stat cards tetap (providers / requests / errors / tokens), tapi mengikuti filter waktu yang dipilih (§7).
- Usage matrix v3 tetap (per provider: requests, errors, tokens used, tokens remaining) + tabel per-model dengan mini bar — keduanya mengikuti filter waktu.
- Recent requests (5 terakhir) tetap.

## 7. Usage & Analytics upgrade

Mengadopsi kedalaman halaman Usage & Analytics 9router, dengan data yang Meguri punya:

- **Filter waktu** di Overview (dan halaman Quota): `Today | 7D | 30D`. Berlaku untuk matrix, tabel per-model, dan stat cards.
  - Butuh **riwayat harian**: store menyimpan agregat per hari (per provider + per model) 30 hari terakhir, persisten di `data/meguri-state.json`. `Today` = hari ini; `7D`/`30D` = jumlah 30 hari ke belakang. Reset harian v3 tetap (angka "hari ini" = bucket hari berjalan).
- **Pisah input/output token.** Saat ini store hanya mencatat total token. v4 mencatat `prompt_tokens` + `completion_tokens` per request (dari `usage` upstream; streaming mengambil dari chunk terakhir seperti sekarang; kalau upstream tidak mengembalikan usage, dicatat 0).
  - Tampilan: kolom Tokens Used dipecah jadi Input / Output (di matrix dan tabel per-model), plus total.
- **Estimasi biaya (EST. COST).** Tabel harga di config, per model: `price_per_mtok: {input, output}` dalam USD. Meguri menghitung estimasi dari pemakaian × harga. Selalu diberi label "estimasi, bukan tagihan sebenarnya" (seperti 9router). Kalau model tidak punya harga di config, biayanya tampil `—` (tidak ditebak).
- **Top Models + By Provider.** Bagian yang sudah ada di Overview v3 diperluas: Top Models (urut token terbanyak, mengikuti filter waktu) dan By Provider (sudah ada sebagai matrix).
- **Cached tokens: TIDAK masuk v4.** Meguri tidak punya caching (belum ada fitur prompt-cache). Tidak ditampilkan supaya tidak mengarang data.

## 8. Combos (halaman Routing jadi Combos)

9router punya Combos: Fallback, Round Robin, Smart Router, Fusion. Meguri sudah punya konsep yang sama dalam bentuk alias — v4 menampilkannya sebagai Combos:

- Sidebar `Routing` diganti jadi **`Combos`**.
- Tiap alias (`auto`, `fast`, `smart`) = satu kartu combo: nama, badge strategi **Fallback**, rantai provider berurutan (groq → gemini → openai → anthropic), model pertama tiap provider.
- `Default order` ditampilkan sebagai kartu combo `Default` (fallback chain untuk model tanpa alias).
- **Strategi lain (Round Robin antar model, Smart Router, Fusion) TIDAK dibangun di v4.** Alasannya: Round Robin antar model butuh aturan pemilihan; Smart Router butuh model penilai (biaya + latensi tambahan); Fusion menagih semua model panel + judge (biaya N+1 per request). Ketiganya dicatat di README sebagai roadmap, bukan dikerjakan di v4.
- Perilaku routing tidak berubah: failover di 401/403/429/5xx/network, 4xx lain fail-fast.

## 9. Halaman Quota (baru)

9router punya Quota Tracker sendiri. Meguri v3 sudah punya datanya (token pools) tapi tersebar di Overview/Models. v4 mengangkatnya jadi halaman sendiri:

- Sidebar baru **`Quota`** (di bawah Models).
- Tabel pool: nama pool, model di dalamnya, limit/hari, terpakai, sisa + segmented bar (sama seperti di Models), **hitung mundur sampai reset** (tengah malam waktu server, contoh `reset dalam 5j 12m`).
- Auto-refresh: halaman me-refresh data tiap 30 detik (toggle on/off, default on). Halaman lain tetap refresh saat dibuka (tidak diubah).
- Data dari endpoint `/api/model-usage` yang sudah ada (tambah field `reset_in` kalau perlu; kalau tidak perlu, hitung mundur dihitung di frontend dari jam server).

## 10. Halaman Connect (baru)

9router punya CLI Tools (daftar CLI yang bisa disambungkan). Meguri versi murahnya — dan sangat berguna buat adopsi: halaman panduan.

- Sidebar baru **`Connect`** (di bawah Playground, seksi TRY IT).
- Isi: cara menyambungkan alat lain ke Meguri sebagai endpoint OpenAI-compatible:
  - **Claude Code:** contoh `ANTHROPIC_BASE_URL=http://localhost:8080/v1` + model (alias `auto` / model konkret).
  - **OpenCode:** contoh config JSON `models` / `provider` menunjuk ke Meguri.
  - **curl / klien OpenAI generik:** contoh `POST /v1/chat/completions` dengan `base_url` Meguri.
- Endpoint dan daftar model diambil dari config yang sedang jalan (dinamis, bukan teks mati). Tidak ada tombol install — hanya panduan copy-paste.

## 11. Responsif + tema

- **Tema:** dark + amber/gold dipertahankan. Tidak ikut oranye 9router. Spacing lebih lega dari v3 (kartu lebih besar, padding lebih longgar).
- **Mobile (≤720px):** sidebar kiri diganti **hamburger + drawer overlay** (sidebar tidak lagi memakan lebar layar sebagai icon rail). Tabel (matrix, requests, providers) berubah jadi kartu bertumpuk (stacked). Kartu model: icon box tetap di kiri, bar token pindah ke bawah (full width) di layar sangat sempit.
- **Desktop (>720px):** sidebar collapsible seperti sekarang (232px / 64px icon rail, pilihan tersimpan).
- Verifikasi wajib di dua ukuran: desktop 1280×900 dan HP 390×844.

## 12. Di luar scope v4 (dicatat, tidak dibangun)

- **Provider OAuth / subscription** (Claude Code, Antigravity, dsb. seperti 9router): butuh alur OAuth, penyimpanan sesi, dan ada risiko akun kena ban (9router sendiri memberi warning). Keputusan besar — butuh diskusi sendiri.
- **Auth kunci lokal untuk endpoint** (Create Key ala 9router): butuh keputusan desain sendiri.
- **Token Saver** (kompres output/konteks ala 9router: RTK/Headroom/Caveman): ide diambil sebagai konsep, tapi dengan nama dan cara Meguri sendiri, di lain waktu. Tidak boleh mengubah isi jawaban tanpa persetujuan.
- **Smart Router & Fusion:** lihat §8.
- **Multi-user, billing, Docker, hosted version:** tetap di luar scope (seperti MVP v0.1.0).

## 13. Perubahan data & API

- **Config (`internal/config`):** tiap provider boleh punya `kind` (default `"api-key"`); tabel harga opsional per model `price_per_mtok: {input, output}` (USD per 1 juta token); `token_pools` sudah ada (v3), tidak berubah.
- **Store (`internal/store`):** (a) riwayat harian 30 hari (bucket per tanggal, per provider + per model, persisten); (b) catat prompt vs completion token per request, bukan hanya total; (c) reset harian v3 tetap. Jaga struktur rapi: perubahan store di file store, bukan di router/server.
- **Server (`internal/server`):** `GET /api/usage` dan `GET /api/model-usage` mendapat parameter `?range=today|7d|30d` (default `today`). Tidak ada endpoint yang dihapus. Halaman detail provider memakai endpoint yang sudah ada.
- **UI (`internal/ui`):** `icons/` (lihat §4), halaman baru Quota + Connect, halaman detail provider (`#/providers/<nama>`), filter waktu di Overview + Quota, drawer mobile. Tidak ada framework baru.

## 14. Kriteria selesai (acceptance)

1. `go build ./...`, `go vet ./...`, `go test ./...`, gofmt bersih, `node --check` untuk `app.js`. Test baru: riwayat harian + filter range, pisah input/output, estimasi biaya (termasuk model tanpa harga → `—`), pool countdown.
2. Verifikasi live dengan mock upstream + placeholder key (tanpa key asli): kirim chat dengan model konkret, cek angka di Overview/Models/Quota berubah benar; cek filter 7D/30D; cek halaman detail provider; cek modal/keys tetap jalan.
3. Screenshot semua halaman di desktop 1280×900 **dan** HP 390×844, dilihat satu per satu: icon tampil benar (bukan kotak kosong), tidak ada teks terpotong, tidak ada error JS, tidak ada chip model numpuk di Providers.
4. README diperbarui (icon + providers v4 + usage/cost + combos + quota + connect). Example config diperbarui (contoh `kind`, contoh harga dengan label CONTOH).
5. Commit kecil satu per satu ke `master` (aturan "penghijauan" Arief), tree bersih, tidak ada key asli di mana pun.

## 15. Pertanyaan untuk Arief

1. Scope v4 di atas disetujui, atau ada yang mau dicoret/ditambah?
2. Estimasi biaya: setuju pakai tabel harga di config (kamu isi harga per model sendiri)?
3. OAuth providers + auth kunci lokal: benar ditunda ke lain waktu?
4. Nama sidebar `Routing` jadi `Combos` — setuju?
