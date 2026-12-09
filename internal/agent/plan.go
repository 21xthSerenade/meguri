package agent

// PlanFor builds the deterministic plan for one agent kind. Plans
// are templates, never model output: the steps a run may take are
// fixed before any model text exists, so injected instructions in a
// prompt or a tool result cannot add a step.
//
// Titles follow the Meguri Mobile Mockup's agentPlanFor (Indonesian;
// the UI chrome around them is translated, the plan itself is
// stored in Indonesian like the mockup).
func PlanFor(kind, prompt string) Plan {
	host := GitHostFor(prompt)
	switch kind {
	case AgentGitNew:
		name := "GitHub"
		if h, ok := GitHosts[host]; ok {
			name = h.Name
		}
		return Plan{
			Kind: kind, Title: "Project baru di " + name, GateAt: 4,
			Steps: []Step{
				{Title: "Buat repo baru di " + name, Detail: "Repo publik dengan README + .gitignore", Kind: KindGit, NeedsPermission: true},
				{Title: "Clone ke workspace lokal", Detail: "git clone ke workspace chat ini", Kind: KindGit, NeedsPermission: true},
				{Title: "Bangun project-nya", Detail: "Tulis index.html + style.css + app.js", Kind: KindWrite, NeedsPermission: true},
				{Title: "Commit", Detail: "git commit -m \"Initial commit\"", Kind: KindRun, NeedsPermission: true},
				{Title: "Push ke " + name, Detail: "Kirim semua file ke repo — perlu izin Anda dulu", Kind: KindGit, NeedsPermission: true, Irreversible: true},
			},
			WriteSummary: "membuat repo di akun " + name + " Anda, clone ke lokal, menulis file project, lalu commit",
			CmdSummary:   "menjalankan git clone & git commit di workspace lokal",
		}
	case AgentGitClonePR:
		name := "GitHub"
		if h, ok := GitHosts[host]; ok {
			name = h.Name
		}
		return Plan{
			Kind: kind, Title: "Clone repo & buka Pull Request", GateAt: 4,
			Steps: []Step{
				{Title: "Clone repo dari " + name, Detail: "git clone ke workspace chat ini", Kind: KindGit, NeedsPermission: true},
				{Title: "Buat branch baru", Detail: "git checkout -b fitur/perubahan-baru", Kind: KindRun, NeedsPermission: true},
				{Title: "Kerjakan perubahannya", Detail: "Tulis & ubah file sesuai permintaan Anda", Kind: KindWrite, NeedsPermission: true},
				{Title: "Commit perubahan", Detail: "git commit -m \"feat: perubahan baru\"", Kind: KindRun, NeedsPermission: true},
				{Title: "Push branch & buka Pull Request", Detail: "PR ke branch main — perlu izin Anda dulu", Kind: KindGit, NeedsPermission: true, Irreversible: true},
			},
			WriteSummary: "clone repo dari akun " + name + " Anda, membuat branch baru, menulis perubahan, lalu commit",
			CmdSummary:   "menjalankan git clone, git checkout -b & git commit di workspace lokal",
		}
	case AgentBuildGame:
		return Plan{
			Kind: kind, Title: "Buat game", GateAt: -1,
			Steps: []Step{
				{Title: "Susun konsep & aturan main", Detail: "Genre, cara main, dan kondisi menang/kalah", Kind: KindRead},
				{Title: "Tulis kode game", Detail: "index.html + game.js", Kind: KindWrite, NeedsPermission: true},
				{Title: "Jalankan & tes", Detail: "Buka preview lokal, periksa tidak ada error", Kind: KindRun, NeedsPermission: true},
				{Title: "Rapikan & tampilkan hasil", Detail: "Preview siap dimainkan langsung dari chat", Kind: KindPreview},
			},
			WriteSummary: "menulis file index.html dan game.js",
			CmdSummary:   "menjalankan preview lokal untuk mengetes game-nya",
		}
	case AgentFixError:
		return Plan{
			Kind: kind, Title: "Perbaiki error", GateAt: -1,
			Steps: []Step{
				{Title: "Baca pesan error & cari sumbernya", Detail: "Telusuri file dan baris yang bermasalah", Kind: KindRead},
				{Title: "Tulis perbaikannya", Detail: "Ubah bagian yang rusak saja, sisanya tidak disentuh", Kind: KindWrite, NeedsPermission: true},
				{Title: "Jalankan ulang untuk verifikasi", Detail: "Pastikan error-nya hilang", Kind: KindRun, NeedsPermission: true},
				{Title: "Ringkasan penyebab & solusi", Detail: "Apa penyebabnya dan kenapa perbaikan ini bekerja", Kind: KindSummary},
			},
			WriteSummary: "mengubah file yang bermasalah",
			CmdSummary:   "menjalankan pemeriksaan verifikasi",
		}
	case AgentEditFile:
		return Plan{
			Kind: kind, Title: "Edit file", GateAt: -1,
			Steps: []Step{
				{Title: "Baca file yang sekarang", Detail: "Cek isi & struktur sebelum mengubah apa pun", Kind: KindRead},
				{Title: "Tulis perubahannya", Detail: "Hanya bagian yang Anda minta", Kind: KindWrite, NeedsPermission: true},
				{Title: "Jalankan pemeriksaan cepat", Detail: "Pastikan file tetap valid setelah diubah", Kind: KindRun, NeedsPermission: true},
				{Title: "Tampilkan ringkasan perubahan", Detail: "Diff singkat: apa yang ditambah/diubah/dihapus", Kind: KindSummary},
			},
			WriteSummary: "menulis ulang file dengan perubahan Anda",
			CmdSummary:   "menjalankan pemeriksaan validasi pada file hasil edit",
		}
	case AgentRunCommand:
		return Plan{
			Kind: kind, Title: "Jalankan perintah", GateAt: -1,
			Steps: []Step{
				{Title: "Periksa perintahnya", Detail: "Hanya perintah yang diizinkan yang boleh jalan", Kind: KindRead},
				{Title: "Jalankan perintah", Detail: "Di workspace chat ini, dengan batas waktu", Kind: KindRun, NeedsPermission: true},
				{Title: "Tampilkan hasilnya", Detail: "Output perintah + status selesai/gagal", Kind: KindSummary},
			},
			WriteSummary: "tidak menulis file",
			CmdSummary:   "menjalankan perintah yang Anda minta (hanya yang diizinkan)",
		}
	case AgentGeneric:
		return Plan{
			Kind: kind, Title: "Kerjakan dengan Agent Mode", GateAt: -1,
			Steps: []Step{
				{Title: "Baca permintaan & susun langkah", Detail: "Tentukan hasil akhirnya dulu", Kind: KindRead},
				{Title: "Tulis hasilnya", Detail: "File ditulis ke workspace chat ini", Kind: KindWrite, NeedsPermission: true},
				{Title: "Periksa & tampilkan hasil", Detail: "Preview + ringkasan di chat", Kind: KindPreview},
			},
			WriteSummary: "menulis file hasil ke workspace chat ini",
			CmdSummary:   "menjalankan pemeriksaan pada hasil",
		}
	default: // AgentBuildPage
		return Plan{
			Kind: AgentBuildPage, Title: "Bangun halaman", GateAt: -1,
			Steps: []Step{
				{Title: "Baca permintaan & susun struktur", Detail: "Layout, bagian halaman, dan gaya visualnya", Kind: KindRead},
				{Title: "Tulis file halaman", Detail: "index.html + style.css", Kind: KindWrite, NeedsPermission: true},
				{Title: "Jalankan build & render preview", Detail: "Periksa file lalu tampilkan hasilnya", Kind: KindRun, NeedsPermission: true},
				{Title: "Cek hasil & rapikan", Detail: "Pastikan pas di layar HP maupun desktop", Kind: KindPreview},
			},
			WriteSummary: "menulis file index.html dan style.css",
			CmdSummary:   "menjalankan pemeriksaan pada file halaman",
		}
	}
}

// RepoNameFor derives a safe repo slug from a prompt ("catatan" ->
// "catatanku", like the mockup's repoNameFor).
func RepoNameFor(prompt string) string {
	t := lower(prompt)
	switch {
	case contains(t, "catatan"):
		return "catatanku"
	case contains(t, "login"):
		return "halaman-login"
	case contains(t, "portofolio"), contains(t, "portfolio"):
		return "portofolio"
	case contains(t, "game"):
		return "game-baru"
	default:
		return "project-baru"
	}
}

// Slugify turns free text into a lowercase [a-z0-9-] slug (max 50
// chars, "project-baru" when nothing usable remains).
func Slugify(s string) string {
	s = lower(s)
	var b []byte
	lastDash := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b = append(b, byte(r))
			lastDash = false
		case r == ' ' || r == '-' || r == '_':
			if len(b) > 0 && !lastDash {
				b = append(b, '-')
				lastDash = true
			}
		}
		if len(b) >= 50 {
			break
		}
	}
	out := string(b)
	for len(out) > 0 && out[len(out)-1] == '-' {
		out = out[:len(out)-1]
	}
	if out == "" {
		return "project-baru"
	}
	return out
}
