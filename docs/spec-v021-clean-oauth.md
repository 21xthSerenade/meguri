# Spek: Meguri v0.2.1 — Terminal Bersih, Keys Bersih, OAuth Connections

> Status: ✅ BUILT — v0.2.1 (selesai 2026-12-01, commit `474982f`–`037ac13` + README & spek ini, semua tes hijau).
> Yang berubah dari v0.2.0: spek ini MEREVISI §6a spek CLI (footer pindah dari bawah
> ke atas, lihat §3c) — bukan tambahan, tapi perubahan perilaku yang Arief minta
> setelah ngetes langsung di Termux.
>
> Catatan build (penyimpangan dari spek, dicatat bukan disembunyikan):
> - §5e/§6: header OAuth `anthropic-beta: oauth-2025-04-20` (BUKAN draft spek
>   `claude-code-20250514` — diverifikasi dari sumber build-time; `oauth-2025-04-20`
>   yang wajib untuk token OAuth). User-Agent `claude-cli/2.1.322`, X-Stainless-*
>   sesuai tangkapan header 9router.
> - §10: Gemini OAuth menambah satu field config baru, `oauth_client_id`
>   (spek bilang "tidak ada field config baru") — client id harus jadi nilai
>   config karena tidak ada cara lain menyimpannya; tanpa client id asli,
>   Gemini OAuth berstatus "code ready, needs client registration".
> - §4 (validasi): provider TANPA key juga tidak wajib punya models/discover
>   (sebelumnya wajib salah satu) — kalau tidak, menghapus key terakhir dari
>   provider non-discover akan membuat server gagal start.
> - §13.5 (live test Claude Code OAuth dengan akun Arief) TIDAK dilakukan —
>   diganti verifikasi melawan mock authorize/token server lokal; live test
>   tetap open item untuk Arief. Registrasi Google OAuth client juga open
>   item (butuh login Google Arief di Cloud Console).
> - §3 (popup): popup `/` TIDAK BOLEH menimpa riwayat chat — saat verifikasi
>   live ketemu bug: popup menggambar 5 baris di atas prompt menimpa balasan
>   terakhir, dan Esc menghapus baris itu tanpa mengembalikan riwayat.
>   Perbaikan (commit `fix(cli)` setelah `2b53985`): saat popup dibuka,
>   editor mencetak baris kosong dulu sehingga prompt turun dan popup
>   mendarat di baris kosong (ruang yang sudah dipesan dipakai ulang saat
>   popup dibuka-tutup lagi di baris yang sama); buffer 4 baris kosong di
>   jalur resume dihapus karena sudah digantikan mekanisme dinamis ini.
>   Tes regresi: `TestPopupMakesRoom`.
> - §3 (reset): `/reset` TIDAK menampilkan splash lagi — splash hanya di
>   first-open chat kosong (resume juga skip splash, sesuai spek).
> - Claude Code: system prompt diawali baris identitas Claude Code
>   ("You are Claude Code, Anthropic's official CLI for Claude.") —
>   permukaan OAuth mengharapkan baris itu; user system message tetap
>   diteruskan sesudahnya.

## §1. Tujuan

Tiga keluhan Arief setelah ngetes v0.2.0 langsung di Termux HP-nya (2026-12-01
~09:00 WIB, `go install` jalan, arrow key jalan, browser kebuka otomatis):

1. **Meguri Chat masih keliatan nyampah** — garis footer numpuk tiap habis balas
   chat, bekas popup nempel di layar, header nggak digambar ulang.
2. **WebUI API Keys udah keisi key sample di semua provider dan nggak bisa dihapus**
   — user baru harus mulai dari kosong dan masukin key sendiri lewat WebUI.
3. **Models cuma muncul buat Groq** — provider lain kosong, karena key sample-nya
   ditolak pas discovery (401).

Plus satu ide besar yang Arief setujui: **OAuth "Connections" ala 9router** —
login pakai akun (bukan API key), mulai dari Claude Code, lalu Gemini. v0.2.1
membereskan ketiganya.

## §2. Keputusan yang sudah dikunci

1. **Terminal dibersihin di tiap transisi** — pas jalanin `meguri`, pas masuk
   Meguri Chat, dan pas exit sebelum menu awal muncul (§3).
2. **Footer pindah ke ATAS** jadi status bar yang nempel; chat-nya scroll di
   bawahnya, jadi chat lama tetap bisa dibaca ke atas (§3c).
3. **User baru mulai dari kosong** — config contoh tanpa key apa pun; key
   ditambah lewat WebUI dan kesimpen lokal sampai config dihapus (§4).
4. **OAuth sekalian masuk spek ini** — Claude Code dulu (alurnya udah terbukti
   di 9router), Gemini nyusul (§5, §6).
5. **Risk Notice wajib** untuk koneksi Claude Code — sesi OAuth langganan itu
   tidak resmi buat proxy/router, akun bisa dibatasi (§5g).
6. **Diskusi dulu, spek dulu, baru bangun.** (Keputusan ini.)
7. **Dua mode auth** — Gemini dan Anthropic (Claude Code) bisa dipakai lewat
   API key ATAU Connections (OAuth). OpenAI dan Groq tetap keys-only (§7).
8. **Auto atau model konkret itu pilihan user, bukan default sistem** —
   dipilih di Meguri Chat lewat `/model`, di WebUI lewat halaman Combos
   (rantai alias auto/fast/smart) dan picker model di Playground. CLI dan
   WebUI saling sinkron karena dua-duanya baca dari server yang sama
   (daftar model + alias yang sama). `claude-code` TIDAK masuk alias
   `auto` otomatis; user yang menambahkannya kalau mau (§5f).
9. **Splash banner pas pertama buka Meguri Chat** — tulisan "Meguri Chat"
   besar di tengah (ASCII art), ukurannya menyesuaikan lebar terminal
   otomatis; hilang pas pesan pertama dikirim, nama Meguri Chat kembali
   ke header kiri atas (§3f).
10. **Header Meguri Chat dibikin keren ala OpenCode** — wordmark "Meguri
    Chat" dengan styling (tebal + warna amber) di status bar atas, plus
    info model yang sedang dipakai yang berubah langsung saat user ganti
    model lewat `/model` (§3c).
11. **Meguri Chat tampil kayak aplikasi chatting** — tiap pesan jadi blok
    dengan pembatas, spasi 1 baris antar pesan, label `You` (user) dan
    `Meguri` (AI) (§3g).
12. **Wrap pesan rata sebaris (hanging indent)** — pesan panjang yang turun
    ke baris berikut lanjutannya rata dengan kolom teks, bukan jatuh di
    bawah prefix `You ›` / `Meguri ›` (§3g).
13. **Gemini OAuth pakai permukaan Developer API dulu** — memakai kode
    provider Gemini yang sudah ada (Bearer token, discovery biasa).
    Permukaan Code Assist jadi opsi belakangan (§6c).

## §3. Pilar 1 — Terminal bersih

### 3a. Clear screen pas jalanin `meguri`

- Perintah `meguri` (menu) maupun `meguri chat` langsung: **bersihin layar dulu**
  sebelum gambar apa pun. Output terminal sebelumnya (mis. hasil `pkg install`,
  perintah `go install`) tidak boleh kelihatan lagi di atas menu/chat.
- Implementasi: satu ANSI clear (`ESC[2J` + home) di awal `runMenu` dan `runChat`,
  sebelum render pertama. Jangan clear di tengah jalan kecuali di titik-titik §3b/§3d.

### 3b. Clear screen pas masuk Meguri Chat

- Dari menu (Open Meguri Chat / Terminal Chat) maupun `meguri chat` langsung:
  bersihin layar sebelum gambar layar chat (header + resume prompt + prompt).
- Layar chat selalu mulai dari kanvas kosong — tidak ada sisa menu di atasnya.

### 3c. Footer pindah ke ATAS (status bar) + chat scroll di bawahnya

Ini perubahan dari §6a spek CLI (footer tadinya di bawah, di-redraw tiap selesai
tukar pesan — itu yang bikin garis footer numpuk).

- **Baris 1 layar = status bar yang nempel**, isinya: kiri wordmark
  **"Meguri Chat"** dengan styling ala OpenCode (tebal + warna amber,
  bukan teks polos) + info model yang sedang dipakai
  (`Meguri Chat · model: <aktif>`), kanan `<N> tokens · est. $X` (cost
  cuma muncul kalau > 0, sama kayak sekarang). Status bar **tidak pernah**
  ke-scroll dan **tidak pernah** ke-print ulang sebagai baris baru — dia
  ditulis ulang di tempat yang sama tiap ada perubahan angka **atau tiap
  user ganti model lewat `/model`** (nama model di baris ini berubah
  langsung, tanpa restart chat).
- **Baris 2 sampai bawah = area chat yang scroll normal.** Pesan user, jawaban
  (streaming), dan pesan error tampil di sini, baris demi baris, dan layar
  scroll ke atas secara alami kalau sudah penuh — jadi chat lama tetap bisa
  dibaca dengan scroll ke atas.
- Cara teknis (diserahkan ke build, tapi arahnya dikunci di sini): pakai
  **scroll region ANSI (DECSTBM)** — set region scroll ke baris 2..bawah, tulis
  status bar di baris 1 di luar region. Kalau DECSTBM bermasalah di Termux saat
  dites, fallback-nya full redraw layar tiap ada update (header + semua pesan +
  status bar), bukan nambah baris footer baru. **Yang dilarang:** nambah baris
  status sebagai baris chat (perilaku v0.2.0 yang bikin nyampah).
- Header lama ("Meguri Chat — model: auto" + "Type / for commands...") dilebur
  ke status bar + satu baris hint di bawahnya saat pertama masuk chat; setelah
  itu tidak diulang-ulang.
- `/usage`, `/help`, dan pesan error tampil sebagai baris chat biasa di area
  scroll (bukan overlay yang nimpa baris lain).

### 3d. Clear screen pas exit, baru munculin menu awal

- `/exit` dari chat (alur menu): bersihin layar dulu, baru gambar menu
  server-jalan (§3a spek CLI). Sisa chat tidak boleh kelihatan di atas menu.
- `meguri chat` langsung (tanpa menu): `/exit` → bersihin layar → keluar ke
  shell (perilaku sekarang, ditambah clear).
- Stop WebUI / Exit dari menu: tetap bersihin terminal seperti sekarang.

### 3e. Popup menutup = area dikembalikan (perbaikan bekas baris)

- Akar masalah bekas baris di foto CLI: popup `/` dan picker `/model` digambar
  dengan menimpa baris di atas prompt, tapi pas ditutup baris-baris itu tidak
  digambar ulang — sisa popup-nya nempel.
- Aturan baru: **setiap overlay yang ditutup harus mengembalikan area yang
  ditutupinya** — caranya redraw ulang baris-baris area chat yang ketutup
  (dari histori pesan yang tersimpan di memori sesi), atau clear area popup
  + tulis ulang baris chat yang relevan. Popup tidak boleh meninggalkan
  satu baris pun setelah ditutup.
- Verifikasi visual: screenshot/foto tiap momen (buka popup → tutup popup →
  layar harus sama persis kayak sebelum popup dibuka, kecuali baris yang
  memang berubah karena isi baru).

### 3f. Splash banner pas pertama buka Meguri Chat

- Saat masuk Meguri Chat dengan **sesi kosong** (bukan resume, lihat bawah),
  layar menampilkan splash dulu: tulisan **"Meguri Chat" besar di tengah
  layar** (ASCII art, gaya OpenCode), di bawahnya satu baris hint singkat
  (mis. `Type / for commands · model: auto`) — baru setelah itu prompt
  input muncul di bawah.
- **Ukuran menyesuaikan otomatis** — lebar banner dihitung dari lebar
  terminal saat itu (deteksi ukuran terminal di awal masuk chat). Kalau
  terminal sempit (mis. Termux portrait), banner mengecil sendiri ke versi
  yang lebih pendek; kalau sangat sempit, fallback ke teks biasa yang
  tetap di tengah. Jangan sampai banner kepotong atau bikin layar berantakan.
- **Banner hilang pas pesan pertama dikirim** — begitu user menekan Enter
  untuk pesan pertama, layar dibersihkan dan tampilan berubah ke layout
  chat normal (§3c + §3g): status bar di atas, pesan-pesan di bawahnya.
  Nama "Meguri Chat" kembali tampil di header kiri atas (status bar).
- **Resume (lanjut chat terakhir) tidak menampilkan splash** — kalau user
  memilih Continue last chat di resume prompt, langsung masuk ke layout
  chat normal dengan histori dimuat (tidak ada splash yang menunda).
- Splash tidak menghalangi input: user bisa langsung mengetik (tidak perlu
  menekan tombol apa pun untuk melewati splash).

### 3g. Tampilan kayak aplikasi chatting

- Tiap pesan (user dan AI) adalah **satu blok**: baris label
  (`You ›` untuk user, `Meguri ›` untuk AI — kapital, bukan `you`/`meguri`
  kecil seperti v0.2.0), diikuti isi pesan, lalu **spasi 1 baris kosong**
  sebelum blok berikutnya. Ada **pembatas** tipis antar blok (garis `─`
  atau pemisah visual yang setara) supaya batas tiap pesan jelas.
- **Border kotak penuh di tiap bubble adalah target polish, bukan syarat
  wajib** — karena jawaban streaming (teks mengalir sambil jalan) bikin
  border bawah baru bisa digambar setelah jawaban selesai, dan hitungan
  wrap-nya rawan salah. Syarat wajibnya: pembatas + label + spasi 1 baris
  (§3g di atas). Kalau saat build border kotak terbukti bersih di Termux
  (screenshot membuktikan), boleh dipakai; kalau tidak, tetap dengan
  pembatas.
- **Wrap rata sebaris (hanging indent)** — pesan panjang yang melewati
  ujung layar otomatis turun ke baris berikut, dan **baris lanjutannya
  rata dengan kolom teks** (sejajar dengan teks setelah prefix), bukan
  jatuh di bawah prefix `You ›` / `Meguri ›`. Contoh:
  ```
  Meguri › Halo, saya adalah Meguri. Saya siap
          membantu tugas apapun yang anda berikan!
  ```
  Implementasi: wrap dihitung dari lebar terminal dikurangi lebar prefix;
  baris lanjutan diisi spasi sebanyak lebar prefix. Berlaku juga saat
  streaming (wrap dihitung bertahap seiring teks mengalir) dan saat user
  mengetik pesan panjang (input yang wrap juga rata).
- Lebar terminal dideteksi di awal masuk chat dan dipakai untuk semua
  hitungan wrap + ukuran splash (§3f). Perubahan ukuran terminal di tengah
  chat (resize) ditangani sebaik mungkin (wrap ulang saat redraw berikutnya);
  tidak wajib sempurna di v0.2.1.

## §4. Pilar 2 — Keys bersih (user baru mulai dari kosong)

### 4a. Config contoh tanpa key

- `configs/meguri.example.yaml` dikirim dengan **daftar `keys` kosong** di
  keempat provider (`keys: []`), tanpa string placeholder apa pun
  (`gsk-REPLACE-...`, `REPLACE-WITH-YOUR-...`, dan sejenisnya dihapus semua).
- Tidak ada lagi key yang "ketaut" di WebUI maupun YAML buat user baru.
  Tugas user adalah masukin key sendiri — dan itu harus bisa dilakukan
  sepenuhnya dari WebUI, tanpa edit YAML.

### 4b. Aturan yang sekarang menghalangi — harus diubah

Dua aturan di kode sekarang yang bikin Arief nggak bisa hapus key sample,
dan keduanya harus diubah di v0.2.1 (fakta dari kode, dicek 2026-12-01):

1. `internal/server/server.go` `handleRemoveKey`: menolak hapus key terakhir
   (`"cannot remove the last key of provider"`). Aturan ini **dihapus** —
   key terakhir boleh dihapus, provider-nya jadi tanpa key (§4c).
2. `internal/config/config.go` validasi: menolak config kalau provider tanpa
   key (`"at least one key is required"`). Validasi ini **diubah** — provider
   tanpa key itu VALID, artinya provider tersebut dormant (tidak aktif).
   Validasi "empty key" (string kosong di dalam daftar) tetap dipertahankan.

### 4c. Provider tanpa key = dormant (bukan error, bukan crash)

- Provider tanpa key **tidak dibangun** di router (tidak ikut `buildRouter`).
  Ini wajib karena round-robin key (`internal/provider/client.go`) membagi
  dengan `len(keys)` — nol key = panic kalau provider-nya tetap dibangun.
- Di `/v1/models` dan dashboard, provider dormant **tidak muncul** di daftar
  model (bukan error). Di halaman Providers, kartunya tampil dengan status
  jelas: "No key yet — add a key to load models" (bukan "0 models" yang
  membingungkan).
- Router `order` dan `aliases` yang menyebut provider dormant: alias tetap
  jalan dengan provider lain yang aktif. Kalau **semua** provider dormant
  (user baru banget), chat `auto` tidak gagal dengan 502 mentah — CLI dan
  WebUI menampilkan pesan yang jelas: "No provider connected yet — add an API
  key or connect an account." (§12).
- Discovery (`discover: true`) hanya jalan buat provider yang punya key.
  Provider dormant tidak mencoba discovery (tidak ada 401 yang numpuk di log).

### 4d. Tambah / hapus key lewat WebUI (mekanisme sudah ada, tinggal dibenerin)

- Endpoint server **sudah ada**: `POST /api/keys` (tambah) dan
  `DELETE /api/keys` (hapus), dan `Config.Save()` sudah menulis balik ke
  `meguri.yaml` (mode 0600). Yang harus dikerjakan di v0.2.1:
  - UI: tombol hapus (×/🗑) di tiap key — di grid API Keys **dan** di halaman
    detail provider — yang memanggil `DELETE /api/keys` dengan index yang benar.
  - Verifikasi end-to-end: tambah key → muncul di UI → tersimpan di
    `meguri.yaml` → discovery jalan → models muncul; hapus key → hilang dari
    UI → terhapus dari `meguri.yaml` → provider jadi dormant (atau key
    berikutnya yang dipakai).
  - Hapus key terakhir harus berhasil (lihat §4b.1) dan tidak boleh bikin
    server error atau restart gagal.
- Key yang ditambah lewat WebUI **langsung kesimpen** di `meguri.yaml` lokal
  (file yang sama, gitignored) — nempel terus selama config tidak dihapus
  atau tool tidak di-uninstall total. Tidak ada file `config.json` terpisah
  buat key; `meguri.yaml` adalah tempat penyimpanannya.

### 4e. Empty state dashboard

- Kalau belum ada key sama sekali (user baru): halaman Providers dan API Keys
  menampilkan empty state yang ramah, bukan grid kosong — mis. "No keys yet.
  Add your first API key to start chatting." + tombol ke halaman tambah key.
- Overview tetap jalan (endpoint card + angka nol), tidak error karena
  tidak ada provider aktif.

### 4f. Migrasi user lama (termasuk Arief)

- User yang sudah punya `meguri.yaml` dengan key placeholder: **tidak ada
  pembersihan otomatis** — placeholder tetap di file sampai user menghapusnya
  sendiri sekali lewat UI (setelah §4b diperbaiki, hapus key terakhir bisa).
- README dan halaman API Keys menambahkan satu baris penjelasan: key yang
  diawali `REPLACE-WITH-YOUR-` atau `gsk-REPLACE-` itu placeholder, bukan
  key beneran — hapus saja.

### 4g. Models kosong = gejala yang sama (bukan bug terpisah)

- Akar masalah: key placeholder → discovery ke provider ditolak 401 →
  daftar model kosong → halaman provider kosong. Groq muncul karena key
  Arief asli.
- Setelah §4a–§4d: user tambah key asli → discovery sukses → models
  muncul di halaman provider dan di `GET /v1/models`. Tidak ada perbaikan
  terpisah buat "models kosong" — ini kriteria sukses §4d.
- Selama discovery gagal karena key salah (401), halaman provider
  menampilkan status yang jujur: "Key rejected by provider — check your key"
  (bukan diam-diam kosong).

## §5. Pilar 3 — OAuth Connections: Claude Code (dibangun dulu)

Referensi: 9router v0.5.123, halaman provider "Claude Code" + modal
"Connect Claude Code" + halaman login claude.ai (screenshot Arief
2026-12-01 09:24 WIB), plus riset alur OAuth Claude Code (Auth Code + PKCE).

### 5a. Alur (langkah demi langkah)

1. User klik **Add Connection** di provider Claude Code (dashboard).
2. Meguri membuat PKCE verifier (acak, 43–128 karakter) + `code_challenge`
   (SHA256, base64url, method S256) + `state` (acak, sekali pakai, anti-CSRF).
3. Meguri membuka URL authorize di browser:
   `https://claude.ai/oauth/authorize` dengan `response_type=code`,
   `client_id` Claude Code (§5b), `redirect_uri=http://localhost:8080/callback`,
   `scope=org:create_api_key user:profile user:inference`,
   `code_challenge`, `code_challenge_method=S256`, `state`.
   (Di Termux: `termux-open-url`; kalau browser tidak kebuka, tampilkan
   URL-nya untuk dibuka manual — sama seperti aturan buka browser sekarang.)
4. User login di claude.ai (Google / Apple / email — halaman login
   claude.ai yang biasa). Claude.ai redirect balik ke
   `http://localhost:8080/callback?code=...&state=...`.
5. Meguri mengecek `state` cocok, lalu tukar kode di token endpoint
   `https://console.anthropic.com/v1/oauth/token`:
   `grant_type=authorization_code`, `code`, `redirect_uri` (sama),
   `code_verifier`, `client_id`. (Tanpa client secret — public client.)
6. **Fallback paste manual** (wajib, meniru modal 9router): kalau popup/
   redirect otomatis tidak balik (umum di Termux/HP), modal menampilkan
   langkah paste URL callback secara manual + kolom tempel URL + tombol
   Connect. Meguri mengambil `code` dari URL yang ditempel user.
7. Token disimpan lokal (§5d). Connection tampil sebagai "Connected"
   dengan nama akun (dari `user:profile`) + masa berlaku token.
8. Request chat memakai token itu (§5e). Token diperbarui otomatis
   sebelum kedaluwarsa; kalau refresh gagal, connection jadi
   "Disconnected — sign in again".

### 5b. Client ID: pakai client publik Claude Code

- `client_id` yang dipakai adalah **client publik Claude Code**
  (`9d1c250a-e61b-44d9-88ed-5944d1962f5e`) — client yang sama dipakai
  Claude Code CLI dan 9router. Ini client publik (tanpa secret); PKCE
  yang mengamankan penukaran kode.
- **Meguri tidak bisa daftar client sendiri** — Anthropic tidak menyediakan
  pendaftaran OAuth client publik untuk alur ini. Satu-satunya cara adalah
  memakai client itu, persis seperti 9router. Konsekuensinya dicatat jujur
  di spek dan di UI: Anthropic bisa mengubah atau menonaktifkan client ini
  kapan saja, dan kalau itu terjadi koneksi Claude Code mati sampai ada
  jalan lain (lihat §5g).
- Scope yang diminta: `org:create_api_key user:profile user:inference`.
  Fakta dari riset: `org:create_api_key` **tidak diberikan** lewat client
  publik ini — scope efektifnya `user:profile` + `user:inference`. Scope
  itu sudah cukup buat inference; jangan meminta scope lebih.

### 5c. Callback

- `redirect_uri` = `http://localhost:8080/callback` (port dari `listen`
  di config; kalau user ganti port, callback ikut port itu).
- Server Meguri melayani `GET /callback` selama proses login berjalan:
  menerima `code` + `state`, menukar token (§5a.5), menutup alur dengan
  halaman sukses sederhana ("Connected — you can close this tab").
- `state` yang tidak cocok atau `code` yang sudah dipakai → tolak dengan
  pesan jelas, jangan tukar token.

### 5d. Penyimpanan token

- Token OAuth **tidak** disimpan di `meguri.yaml`. Token tinggal di file
  terpisah `data/meguri-oauth.json` (satu folder dengan `meguri-state.json`),
  mode file `0600`, gitignored — isinya per connection: provider, nama akun,
  `access_token`, `refresh_token`, `expires_at`, `scopes`.
- Refresh otomatis: sebelum `access_token` kedaluwarsa (~24 jam), server
  menukar `refresh_token` di token endpoint (`grant_type=refresh_token`).
  Refresh token berputar tiap kali dipakai (token lama diganti yang baru)
  — simpan hasil refresh terbaru, jangan pakai yang lama.
- **Disconnect / revoke:** tombol Disconnect di connection menghapus token
  dari file + memanggil revoke endpoint kalau tersedia. Setelah disconnect,
  provider kembali ke status "No connections yet".
- Token tidak pernah di-print ke log, tidak pernah dikirim ke browser dalam
  bentuk penuh (masking sama seperti key), dan CLI tidak pernah membacanya
  (aturan yang sama seperti API key: CLI cuma ngomong ke server lewat HTTP).

### 5e. Request path: provider baru `claude-code`

- Claude Code OAuth adalah **provider terpisah** di Meguri (bukan sekadar
  "cara login" di bawah provider `anthropic`), karena endpoint, header,
  dan daftar modelnya beda semua:
  - Nama: `claude-code`, tipe: `claude-code`, `kind: oauth`.
  - Endpoint: `POST https://api.anthropic.com/v1/messages`
    (OpenAI-compatible tidak dipakai di sini; provider ini berbicara
    format pesan Anthropic langsung).
  - Auth: `Authorization: Bearer <access_token>` (bukan `x-api-key`).
  - Header wajib meniru klien Claude Code (dari screenshot Custom Headers
    9router): `Anthropic-Version: 2023-06-01`,
    `Anthropic-Beta: claude-code-20250514` (nilai beta sesuai yang dipakai
    Claude Code saat build — verifikasi ulang saat build),
    `Anthropic-Dangerous-Direct-Browser-Access: true`,
    `User-Agent: claude-cli/<versi>`, `X-App: cli`, plus header
    `X-Stainless-*` (runtime, package, lang, arch, os, timeout) sesuai
    runtime Meguri. Nilai-nilai ini di-hardcode sebagai default provider
    (bukan diambil dari user).
  - Streaming SSE sama seperti provider lain; response dipetakan ke format
    chat Meguri yang sudah ada.
- Satu file baru di `internal/provider/` (`claudecode.go`), mengikuti pola
  provider lain (satu file per provider, interface yang sama). Router,
  failover, dan store tidak berubah bentuk — `claude-code` masuk sebagai
  provider biasa di `router.order` / `aliases` (default: tidak masuk alias
  `auto` sampai user mengaktifkannya — keputusan §2.8).
- **Round Robin antar connections:** kalau user menghubungkan lebih dari
  satu akun Claude Code, ada toggle Round Robin (meniru 9router) — request
  digilir antar connection yang aktif, sama seperti key round-robin sekarang.

### 5f. Models: daftar statis `cc/`

- Permukaan OAuth tidak punya endpoint `/models` publik — daftar model
  di-hardcode sebagai daftar statis provider ini (meniru 9router):
  `cc/claude-opus-5-5`, `cc/claude-opus-5`, `cc/claude-fable-5-2`
  (nama + label tampilan, mis. "Claude Opus 5.5"), plus kemampuan
  "Disable All" / nonaktifkan per model (meniru 9router).
- Model `cc/` hanya muncul kalau ada connection aktif. Tanpa connection,
  provider tampil dengan "No connections yet" (bukan daftar model kosong).
- Alias `auto`/`fast`/`smart` tidak menyertakan `claude-code` secara
  default (keputusan §2.8) — user bisa menambahkannya ke alias lewat config
  atau dashboard Routing/Combos kalau mau.

### 5g. Risk Notice (wajib, bukan hiasan)

- Di halaman provider Claude Code, tampilkan banner peringatan dengan
  kata-kata yang sama maknanya seperti 9router (bahasa Inggris, sesuai
  dashboard): sesi langganan/OAuth ini **tidak resmi dilisensikan untuk
  pemakaian proxy/router; akun bisa dibatasi atau diblokir; pakai dengan
  risiko sendiri**. User harus melihat banner ini **sebelum** klik
  Add Connection (bukan sesudah).
- README juga mencantumkan peringatan yang sama di bagian Claude Code.
- Meguri tidak pernah mengklaim koneksi ini "resmi" atau "aman dari blokir".

### 5h. Disconnect & error

- Disconnect menghapus token (§5d) dan provider kembali dormant.
- Login dibatalkan user di claude.ai → modal menutup dengan pesan
  "Sign-in cancelled", tidak ada token tersimpan.
- `state` tidak cocok / `code` kedaluwarsa → pesan jelas + ulangi dari awal.
- Refresh gagal (mis. refresh token dicabut dari akun) → connection
  "Disconnected — sign in again", chat yang memakainya gagal dengan pesan
  yang jelas (bukan 502 mentah).

## §6. Pilar 3 — OAuth Connections: Gemini (dibangun setelah Claude Code)

### 6a. Alur

- Sama polanya dengan §5a, tapi ke Google: Meguri membuka
  `https://accounts.google.com/o/oauth2/v2/auth` dengan `response_type=code`,
  `client_id` Meguri sendiri (§6b), `redirect_uri=http://localhost:8080/callback`,
  `scope` (§6c), `access_type=offline` (supaya dapat refresh token),
  `prompt=consent`, plus PKCE S256 + `state`.
- User login dengan **akun Google** (email + password Google, atau "Continue
  with Google"). Tidak ada login Apple atau login non-Google di sini — OAuth
  Google hanya menerima akun Google.
- Kode ditukar di `https://oauth2.googleapis.com/token` menjadi
  access + refresh token; disimpan seperti §5d (file yang sama,
  `data/meguri-oauth.json`, entri terpisah per provider).
- Fallback paste URL callback manual sama seperti §5a.6.
- Refresh otomatis sama seperti §5d.

### 6b. Client ID: Meguri daftar sendiri (beda dengan Anthropic)

- Berbeda dengan Anthropic, Google **membolehkan** pendaftaran OAuth client
  sendiri (Google Cloud Console → OAuth 2.0 Client ID, tipe Desktop app,
  PKCE, tanpa client secret yang disimpan di binary).
- v0.2.1 memakai client ID Meguri sendiri yang didaftarkan saat build
  (client ID publik — bukan secret; client secret desktop app tidak
  di-embed di repo). Cara pendaftaran dan client ID-nya dicatat di README
  bagian developer, supaya siapa pun bisa membuat client sendiri kalau mau.
- Kalau pendaftaran client Meguri ternyata bermasalah saat build, fallback:
  tunda Gemini OAuth ke rilis berikutnya (Claude Code tetap jalan) — jangan
  memblokir rilis.

### 6c. Scope dan permukaan API (diputuskan di Revisi 1 — lihat §2.13)

- Scope yang dipakai: `https://www.googleapis.com/auth/generative-language`
  (atau `.peruserquota`) + `openid` + `email` (untuk nama akun).
- **Permukaan yang dipakai: Developer API dulu.** Token OAuth dipakai
  sebagai Bearer token ke endpoint Gemini yang sama seperti mode API key
  (`generativelanguage.googleapis.com/v1beta/openai`) — jadi kode provider
  Gemini yang sudah ada dipakai ulang, dan discovery model jalan seperti
  biasa. Permukaan **Code Assist** (kuota free ala Gemini CLI) jadi opsi
  belakangan, bukan di v0.2.1.
- **Catatan jujur yang harus masuk spek dan README:** Google sendiri sejak
  September 2024 menyatakan API key adalah cara yang disarankan untuk
  Gemini API, dan OAuth tidak lagi wajib. Kuota gratis yang dikenal dari
  "login Google" itu hidup di permukaan **Gemini CLI / Code Assist**,
  bukan di Gemini API biasa — akun Google itu identitas, sedangkan kuota
  Developer API menempel di proyek Cloud Billing. Jadi "login Google =
  model gratis" tidak otomatis benar di permukaan Developer API; yang
  didapat user dari mode ini adalah kemudahan (tanpa buat API key) dan
  kuota per-user akunnya sendiri.
- Kalau pendaftaran client Meguri (§6b) ternyata bermasalah saat build,
  fallback tetap: tunda Gemini OAuth ke rilis berikutnya (Claude Code
  tetap jalan) — jangan memblokir rilis.

### 6d. Model Gemini via OAuth

- Permukaan Developer API (§6c): discovery model jalan seperti provider
  Gemini biasa (`GET {baseURL}/models` dengan Bearer token) — tidak ada
  daftar statis.
- Model dari connection OAuth tampil dengan penanda yang sama seperti
  model key (tidak ada label "free" khusus — yang menentukan bisa dipakai
  atau tidak adalah akun + kuota, bukan label di UI).

## §7. Matriks provider (ringkasan)

| Provider | API key | OAuth | Keterangan |
|---|---|---|---|
| groq | ✅ | ❌ | Keys only — tidak ada OAuth user. |
| openai | ✅ | ❌ | Keys only — tidak ada OAuth user. |
| gemini | ✅ (AI Studio, free tier) | ✅ Google login (§6) | Keduanya jalan; OAuth setelah Claude Code. |
| anthropic | ✅ (console API key) | ❌ | OAuth Anthropic = provider `claude-code` terpisah (§5). |
| claude-code | ❌ | ✅ claude.ai login (§5) | Provider baru, model `cc/`, Risk Notice wajib. |

- OpenAI dan Groq tetap keys-only — tidak ada jalan OAuth user untuk keduanya,
  dan spek ini tidak mengada-ada.
- "Free" di Meguri tetap berarti: model yang bisa dipakai dengan key/connection
  yang user punya — bukan janji kuota gratis dari Meguri.
- **Dua mode di UI (keputusan §2.7):** di dashboard, Anthropic (API key) dan
  Claude Code (OAuth) ditampilkan sebagai satu keluarga "Anthropic" dengan
  dua mode (API Key / Claude Code), meskipun di balik layar keduanya entri
  provider terpisah. Gemini tampil sebagai satu provider dengan dua mode
  (API Key / Google login), karena endpoint-nya sama sehingga satu entri
  provider cukup (§6).

## §8. Dashboard UI (WebUI)

### 8a. Halaman Providers — kartu Connections

- Di halaman detail tiap provider yang mendukung OAuth (`claude-code`,
  `gemini`), tambah kartu **Connections** di bawah kartu API Keys — jadi
  satu halaman provider menampilkan dua mode sekaligus (API Key di atas,
  Connections di bawah). Keluarga Anthropic ditampilkan sebagai satu
  halaman "Anthropic" dengan mode API Key (provider `anthropic`) dan mode
  Claude Code (provider `claude-code`) — lihat §7.
  - Toggle **Round Robin** (kalau > 1 connection).
  - Daftar connection: nama akun, status (Connected / Disconnected /
    Expired), masa berlaku token, tombol **Disconnect**.
  - Tombol **Add Connection** (membuka modal §8b).
  - Kalau belum ada connection: "No connections yet." + tombol Add.
- Untuk provider `claude-code`, banner **Risk Notice** (§5g) tampil di atas
  kartu Connections — terlihat sebelum Add Connection diklik.

### 8b. Modal Connect (meniru 9router, dengan kata-kata sendiri)

- Judul: "Connect Claude Code" / "Connect Gemini".
- Status: "Waiting for authorization..." setelah URL dibuka.
- Langkah 1: "Open this URL in your browser" + URL authorize + tombol Copy.
- Langkah 2 (fallback): "Or paste the callback URL manually" + kolom tempel
  + tombol Connect.
- Tombol Cancel menutup modal tanpa menyimpan apa pun.

### 8c. Halaman API Keys — tombol hapus + empty state

- Tiap key punya tombol hapus (§4d). Hapus key terakhir **bisa** (tidak ada
  lagi larangan).
- Empty state kalau belum ada key sama sekali (§4e).
- Penanda kecil di key placeholder ("sample — delete me") kalau file config
  lama masih memilikinya, plus satu baris penjelasan (§4f).

### 8d. Halaman Connect

- Panduan "Connect" diperbarui: cara tambah API key + cara OAuth
  (Claude Code, Gemini) — singkat, satu halaman per cara, dengan tautan
  ke halaman provider yang bersangkutan.

## §9. Keamanan & penyimpanan

- API key dan token OAuth **hanya lokal**: `meguri.yaml` dan
  `data/meguri-oauth.json`, mode `0600`, gitignored. Tidak pernah dikirim
  ke server mana pun selain provider-nya sendiri.
- Token/key tidak pernah tampil penuh di log, di dashboard, atau di CLI.
  Dashboard menampilkan masking (mis. `gsk-••••fb98`), sama seperti sekarang.
- CLI (`meguri chat`) tidak pernah membaca key maupun token — aturan lama
  yang dipertahankan.
- Refresh token yang berputar: selalu simpan hasil refresh terbaru; token
  lama dianggap mati.
- Disconnect = hapus token dari disk + revoke kalau endpoint-nya ada.
- Scope yang diminta seminimal mungkin (prinsip least privilege): hanya
  yang dibutuhkan buat inference + nama akun.
- Tidak ada pengiriman data chat ke pihak ketiga selain provider yang
  dipilih user untuk request itu.

## §10. Config

- **`keys` boleh kosong** (lihat §4b.2). Provider tanpa key valid dan
  dormant (§4c).
- **`kind: oauth` jadi nyata** — field `kind` sudah ada di config sejak v4
  (`api-key` / `oauth` / `free-tier`), tapi baru `api-key` yang berfungsi.
  Di v0.2.1, `kind: oauth` berarti: provider ini tidak memakai `keys`,
  melainkan connection OAuth di `data/meguri-oauth.json`.
- **Contoh config baru** (`configs/meguri.example.yaml`): keempat provider
  dengan `keys: []`; tambah entri contoh `claude-code` (kind oauth,
  discover tidak berlaku — model statis §5f) dengan komentar yang jelas.
  Bagian `token_pools` dan `prices` tetap contoh seperti sekarang.
- **Tidak ada field config baru** selain yang sudah ada — connection OAuth
  tidak ditulis di YAML (token berputar, menulis ulang YAML tiap refresh
  akan berisik). Satu-satunya file baru adalah `data/meguri-oauth.json`.
- Migrasi: config lama (dengan key placeholder) tetap bisa dibaca; tidak
  ada migrasi otomatis dan tidak ada perubahan format yang merusak.

## §11. Struktur kode (no spaghetti code)

| File / paket | Isi |
|---|---|
| `internal/cli/screen.go` (baru) | Satu-satunya tempat yang tahu soal clear screen + status bar + scroll region (ANSI/DECSTBM) + splash banner + deteksi ukuran terminal + wrap/hanging indent. Dipakai menu + REPL. |
| `internal/cli/repl.go` (ubah) | Area chat jadi scroll region di bawah status bar (§3c); blok pesan gaya chat-app dengan label `You`/`Meguri`, pembatas, spasi 1 baris (§3g); popup menutup → redraw area (§3e). Logika perintah tidak berubah. |
| `internal/cli/menu.go` (ubah) | Clear screen di tiap transisi (§3a, §3d). |
| `internal/config/config.go` (ubah) | Validasi: `keys` kosong boleh (§4b.2). `kind: oauth` sudah dikenal — tidak ada perubahan bentuk. |
| `internal/server/server.go` (ubah) | `handleRemoveKey`: hapus larangan key terakhir (§4b.1). Handler baru: `GET /callback` (OAuth), `POST /api/oauth/start`, `POST /api/oauth/disconnect`. |
| `internal/oauth/` (baru) | Satu paket untuk semua OAuth: PKCE (verifier/challenge/state), token exchange + refresh, penyimpanan `data/meguri-oauth.json` (0600), revoke. Tidak tahu soal provider spesifik. |
| `internal/provider/claudecode.go` (baru) | Provider `claude-code`: request format Anthropic + header mimikri (§5e), model statis `cc/` (§5f). Satu file, seperti provider lain. |
| `internal/provider/geminioauth.go` (baru) | Provider Gemini via OAuth (permukaan Developer API, §6c) — Bearer token, discovery seperti provider Gemini biasa. |
| `internal/ui/app.js` + `index.html` (ubah) | Tombol hapus key (§8c), empty state (§4e), kartu Connections + modal Connect + Risk Notice (§8a–§8b). |
| `configs/meguri.example.yaml` (ubah) | Keys kosong (§4a) + contoh `claude-code` (§10). |
| `README.md` (ubah) | Cara tambah key, cara OAuth, Risk Notice Claude Code, migrasi user lama. |

- Aturan lama dipertahankan: provider baru = satu file di `internal/provider/`;
  CLI tidak menyentuh router/provider/store langsung; satu commit kecil
  satu-satu ke `master`.

## §12. Error handling

| Situasi | Perilaku |
|---|---|
| Semua provider dormant (belum ada key/connection) | Chat `auto` → pesan jelas "No provider connected yet — add an API key or connect an account." Bukan 502 mentah. |
| Key ditolak provider (401) saat discovery | Status provider: "Key rejected — check your key". Models tetap kosong, bukan diam-diam. |
| Hapus key terakhir | Berhasil; provider jadi dormant (§4b.1). Server tidak error, tidak restart gagal. |
| OAuth dibatalkan user di halaman login | Modal menutup: "Sign-in cancelled". Tidak ada token tersimpan. |
| `state` callback tidak cocok / `code` kedaluwarsa | Tolak, pesan jelas, ulangi dari awal. |
| Refresh token gagal (dicabut dari akun) | Connection: "Disconnected — sign in again". Chat yang memakainya: pesan jelas, bukan 502 mentah. |
| Browser gagal dibuka (Termux tanpa browser) | Print URL authorize + instruksi paste manual (§5a.6). Bukan error. |
| DECSTBM bermasalah di Termux | Fallback full redraw (§3c). Jangan kembali ke footer-numpuk v0.2.0. |
| `data/meguri-oauth.json` rusak / tidak bisa dibaca | Anggap tidak ada connection (log warning), jangan gagalkan start server. |
| Model `cc/` dipilih tanpa connection aktif | "No Claude Code connection yet — connect your account first." |

## §13. Testing & verifikasi (sebelum dibilang selesai)

1. `go build ./...`, `go vet ./...`, `go test ./...`, gofmt — semua hijau.
2. Unit test: PKCE (challenge = SHA256 verifier), validasi config (keys
   kosong valid; key string kosong tetap ditolak), hapus key terakhir,
   provider dormant tidak dibangun di router (tidak ada panic round-robin),
   token storage (simpan → muat → refresh → hapus), state callback.
3. Live vs mock upstream (kayak v4 + CLI): tambah/hapus key lewat WebUI
   (cek `meguri.yaml` ikut berubah), provider dormant tidak muncul di
   `/v1/models`, chat `auto` tanpa provider → pesan jelas (bukan 502).
4. Live terminal: scripted REPL + foto tiap momen — `meguri` (layar
   bersih), masuk chat (layar bersih), buka + tutup popup `/` (tidak ada
   bekas baris), `/exit` (layar bersih → menu). Status bar di atas tidak
   pernah jadi baris baru di aliran chat.
5. Live OAuth Claude Code vs akun Arief (transien, seperti tes Groq):
   login → connection Connected → chat model `cc/` jalan → refresh token
   tersimpan → disconnect menghapus token. (Hanya kalau Arief setuju —
   ini memakai akun pribadinya; tanyakan dulu.)
6. Live Termux di HP Arief (seperti tes 2026-12-01): `go install` →
   `meguri` → chat + footer atas + tambah key lewat WebUI dari HP.
7. Commit kecil satu-satu ke `master`, kayak biasa. README + example config
   diupdate.
8. Splash + tampilan chat (§3f–§3g): foto tiap momen — splash muncul di
   tengah saat pertama buka chat kosong (ukuran menyesuaikan lebar terminal),
   hilang pas pesan pertama dikirim; resume (Continue last chat) langsung
   ke histori tanpa splash; pesan panjang wrap-nya rata sebaris (baris
   lanjutan sejajar kolom teks, bukan di bawah prefix); tiap blok pesan
   dipisah pembatas + 1 baris kosong; label `You` / `Meguri`.
9. Dua mode (§2.7): provider Gemini dan keluarga Anthropic masing-masing
   tampil dengan dua mode di UI; tambah key lewat WebUI dan connect OAuth
   sama-sama mengaktifkan provider-nya; hapus key/disconnect sama-sama
   mengembalikannya ke dormant.

## §14. Out of scope v0.2.1

- Release binaries / GoReleaser (tetap `go install` dulu).
- OAuth provider lain (OpenAI/Groq tidak punya OAuth user; tidak diada-adakan).
- Permukaan Code Assist untuk Gemini OAuth (Developer API dulu, §6c).
- Multi-sesi resume di CLI (tetap satu sesi terakhir, seperti v0.2.0).
- Perubahan alias default (`auto`/`fast`/`smart`) di luar penambahan
  `claude-code` opsional (§2.8).
- Perbaikan tampilan dashboard lain di luar §8.

## §15. Pertanyaan buat Arief — semuanya sudah dijawab (Revisi 1)

1. **Gemini OAuth — permukaan yang mana?** → **DIPUTUSKAN (§2.13, §6c):**
   Developer API dulu (pakai kode provider Gemini yang sudah ada).
   Code Assist jadi opsi belakangan.
2. **Claude Code masuk alias `auto` otomatis atau tidak?** → **DIPUTUSKAN
   (§2.8, §5f):** tidak otomatis — user yang memilih lewat `/model`
   (Meguri Chat) atau Combos (WebUI).
3. **Nama provider di UI** → **DIPUTUSKAN (§2.7, §7, §8a):** "Claude Code"
   sebagai entri provider terpisah di balik layar, tapi di UI tampil
   sebagai satu keluarga "Anthropic" dengan dua mode (API Key / Claude
   Code). Gemini satu provider dengan dua mode (API Key / Google login).
4. **Top bar chat isinya apa?** → **DIPUTUSKAN (§2.10, §3c):** wordmark
   "Meguri Chat" dengan styling ala OpenCode + model yang sedang dipakai
   (berubah langsung saat ganti model) di kiri, `<N> tokens · est. $X`
   di kanan.

> Tidak ada pertanyaan terbuka — spek siap dibangun.
> Sudah dikunci di diskusi: terminal dibersihin + footer di atas (§3);
> keys bersih dari kosong (§4); OAuth sekalian, Claude Code dulu (§5);
> Risk Notice wajib (§5g); dua mode auth (§2.7); pilihan auto di tangan
> user (§2.8); splash + header OpenCode + tampilan chat-app (§2.9–§2.12);
> Gemini Developer API dulu (§2.13).
