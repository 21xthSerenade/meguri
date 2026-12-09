package agent

// PlanFor builds the deterministic plan for one agent kind. Plans
// are templates, never model output: the steps a run may take are
// fixed before any model text exists, so injected instructions in a
// prompt or a tool result cannot add a step.
//
// Titles follow the Meguri Mobile Mockup's agentPlanFor (Indonesian;
// the UI chrome around them is translated, the plan itself is
// stored in Indonesian like the mockup). Every title also carries a
// TitleKey into the UI i18n dictionary (EN/ID/JA): the UI renders
// the translated title when the key exists and falls back to the
// stored Indonesian title for old runs. Host names interpolate
// through the {host} placeholder, never by hardcoding one language.
func PlanFor(kind, prompt string) Plan {
	host := GitHostFor(prompt)
	var p Plan
	switch kind {
	case AgentGitNew:
		name := "GitHub"
		if h, ok := GitHosts[host]; ok {
			name = h.Name
		}
		p = Plan{
			Kind: kind, Title: "Project baru di " + name, TitleKey: "planTitleGitNew", GateAt: 4,
			Steps: []Step{
				{Title: "Buat repo baru di " + name, TitleKey: "planStepCreateRepo", Detail: "Repo publik dengan README + .gitignore", Kind: KindGit, NeedsPermission: true},
				{Title: "Clone ke workspace lokal", TitleKey: "planStepCloneRepo", Detail: "git clone ke workspace chat ini", Kind: KindGit, NeedsPermission: true},
				{Title: "Bangun project-nya", TitleKey: "planStepBuildProject", Detail: "Tulis index.html + style.css + app.js", Kind: KindWrite, NeedsPermission: true},
				{Title: "Commit", TitleKey: "planStepCommit", Detail: "git commit -m \"Initial commit\"", Kind: KindGit, NeedsPermission: true},
				{Title: "Push ke " + name, TitleKey: "planStepPushRepo", Detail: "Kirim semua file ke repo — perlu izin Anda dulu", Kind: KindGit, NeedsPermission: true, Irreversible: true},
			},
			WriteSummary: "membuat repo di akun " + name + " Anda, clone ke lokal, menulis file project, lalu commit",
			CmdSummary:   "menjalankan git clone & git commit di workspace lokal",
		}
	case AgentGitClonePR:
		name := "GitHub"
		if h, ok := GitHosts[host]; ok {
			name = h.Name
		}
		p = Plan{
			Kind: kind, Title: "Clone repo & buka Pull Request", TitleKey: "planTitleGitClonePR", GateAt: 4,
			Steps: []Step{
				{Title: "Clone repo dari " + name, TitleKey: "planStepClonePrRepo", Detail: "git clone ke workspace chat ini", Kind: KindGit, NeedsPermission: true},
				{Title: "Buat branch baru", TitleKey: "planStepNewBranch", Detail: "git checkout -b fitur/perubahan-baru", Kind: KindGit, NeedsPermission: true},
				{Title: "Kerjakan perubahannya", TitleKey: "planStepWorkChanges", Detail: "Tulis & ubah file sesuai permintaan Anda", Kind: KindWrite, NeedsPermission: true},
				{Title: "Commit perubahan", TitleKey: "planStepCommitChanges", Detail: "git commit -m \"feat: perubahan baru\"", Kind: KindGit, NeedsPermission: true},
				{Title: "Push branch & buka Pull Request", TitleKey: "planStepPushPr", Detail: "PR ke branch main — perlu izin Anda dulu", Kind: KindGit, NeedsPermission: true, Irreversible: true},
			},
			WriteSummary: "clone repo dari akun " + name + " Anda, membuat branch baru, menulis perubahan, lalu commit",
			CmdSummary:   "menjalankan git clone, git checkout -b & git commit di workspace lokal",
		}
	case AgentBuildGame:
		p = Plan{
			Kind: kind, Title: "Buat game", TitleKey: "planTitleBuildGame", GateAt: -1,
			Steps: []Step{
				{Title: "Susun konsep & aturan main", TitleKey: "planStepGameConcept", Detail: "Genre, cara main, dan kondisi menang/kalah", Kind: KindRead},
				{Title: "Tulis kode game", TitleKey: "planStepWriteGame", Detail: "index.html + game.js", Kind: KindWrite, NeedsPermission: true},
				{Title: "Jalankan & tes", TitleKey: "planStepTestGame", Detail: "Buka preview lokal, periksa tidak ada error", Kind: KindRun, NeedsPermission: true},
				{Title: "Rapikan & tampilkan hasil", TitleKey: "planStepPolishGame", Detail: "Preview siap dimainkan langsung dari chat", Kind: KindPreview},
			},
			WriteSummary: "menulis file index.html dan game.js",
			CmdSummary:   "menjalankan preview lokal untuk mengetes game-nya",
		}
	case AgentFixError:
		p = Plan{
			Kind: kind, Title: "Perbaiki error", TitleKey: "planTitleFixError", GateAt: -1,
			Steps: []Step{
				{Title: "Baca pesan error & cari sumbernya", TitleKey: "planStepReadError", Detail: "Telusuri file dan baris yang bermasalah", Kind: KindRead},
				{Title: "Tulis perbaikannya", TitleKey: "planStepWriteFix", Detail: "Ubah bagian yang rusak saja, sisanya tidak disentuh", Kind: KindWrite, NeedsPermission: true},
				{Title: "Jalankan ulang untuk verifikasi", TitleKey: "planStepVerifyFix", Detail: "Pastikan error-nya hilang", Kind: KindRun, NeedsPermission: true},
				{Title: "Ringkasan penyebab & solusi", TitleKey: "planStepSummaryFix", Detail: "Apa penyebabnya dan kenapa perbaikan ini bekerja", Kind: KindSummary},
			},
			WriteSummary: "mengubah file yang bermasalah",
			CmdSummary:   "menjalankan pemeriksaan verifikasi",
		}
	case AgentEditFile:
		p = Plan{
			Kind: kind, Title: "Edit file", TitleKey: "planTitleEditFile", GateAt: -1,
			Steps: []Step{
				{Title: "Baca file yang sekarang", TitleKey: "planStepReadFile", Detail: "Cek isi & struktur sebelum mengubah apa pun", Kind: KindRead},
				{Title: "Tulis perubahannya", TitleKey: "planStepWriteEdit", Detail: "Hanya bagian yang Anda minta", Kind: KindWrite, NeedsPermission: true},
				{Title: "Jalankan pemeriksaan cepat", TitleKey: "planStepVerifyEdit", Detail: "Pastikan file tetap valid setelah diubah", Kind: KindRun, NeedsPermission: true},
				{Title: "Tampilkan ringkasan perubahan", TitleKey: "planStepSummaryEdit", Detail: "Diff singkat: apa yang ditambah/diubah/dihapus", Kind: KindSummary},
			},
			WriteSummary: "menulis ulang file dengan perubahan Anda",
			CmdSummary:   "menjalankan pemeriksaan validasi pada file hasil edit",
		}
	case AgentRunCommand:
		p = Plan{
			Kind: kind, Title: "Jalankan perintah", TitleKey: "planTitleRunCommand", GateAt: -1,
			Steps: []Step{
				{Title: "Periksa perintahnya", TitleKey: "planStepCheckCommand", Detail: "Hanya perintah yang diizinkan yang boleh jalan", Kind: KindRead},
				{Title: "Jalankan perintah", TitleKey: "planStepRunCommand", Detail: "Di workspace chat ini, dengan batas waktu", Kind: KindRun, NeedsPermission: true},
				{Title: "Tampilkan hasilnya", TitleKey: "planStepShowResult", Detail: "Output perintah + status selesai/gagal", Kind: KindSummary},
			},
			WriteSummary: "tidak menulis file",
			CmdSummary:   "menjalankan perintah yang Anda minta (hanya yang diizinkan)",
		}
	case AgentGeneric:
		p = Plan{
			Kind: kind, Title: "Kerjakan dengan Agent Mode", TitleKey: "planTitleGeneric", GateAt: -1,
			Steps: []Step{
				{Title: "Baca permintaan & susun langkah", TitleKey: "planStepReadRequest", Detail: "Tentukan hasil akhirnya dulu", Kind: KindRead},
				{Title: "Tulis hasilnya", TitleKey: "planStepWriteResult", Detail: "File ditulis ke workspace chat ini", Kind: KindWrite, NeedsPermission: true},
				{Title: "Periksa & tampilkan hasil", TitleKey: "planStepCheckResult", Detail: "Preview + ringkasan di chat", Kind: KindPreview},
			},
			WriteSummary: "menulis file hasil ke workspace chat ini",
			CmdSummary:   "menjalankan pemeriksaan pada hasil",
		}
	default: // AgentBuildPage
		p = Plan{
			Kind: AgentBuildPage, Title: "Bangun halaman", TitleKey: "planTitleBuildPage", GateAt: -1,
			Steps: []Step{
				{Title: "Baca permintaan & susun struktur", TitleKey: "planStepReadStructure", Detail: "Layout, bagian halaman, dan gaya visualnya", Kind: KindRead},
				{Title: "Tulis file halaman", TitleKey: "planStepWritePage", Detail: "index.html + style.css", Kind: KindWrite, NeedsPermission: true},
				{Title: "Jalankan build & render preview", TitleKey: "planStepBuildPreview", Detail: "Periksa file lalu tampilkan hasilnya", Kind: KindRun, NeedsPermission: true},
				{Title: "Cek hasil & rapikan", TitleKey: "planStepCheckPolish", Detail: "Pastikan pas di layar HP maupun desktop", Kind: KindPreview},
			},
			WriteSummary: "menulis file index.html dan style.css",
			CmdSummary:   "menjalankan pemeriksaan pada file halaman",
		}
	}
	return withFetchStep(p, prompt)
}

// withFetchStep prepends the browser-tool step when the prompt links
// a web page (Gap 6): the fetch_page tool runs first, so the model
// writes from the page's actual content. Git kinds are excluded:
// their plans are fixed 5-step flows with the push gate at index 4,
// and a repo URL in the prompt belongs to the git steps, not the
// browser tool.
func withFetchStep(p Plan, prompt string) Plan {
	if p.Kind == AgentGitNew || p.Kind == AgentGitClonePR {
		return p
	}
	u := firstFetchURL(prompt)
	if u == "" {
		return p
	}
	fetch := Step{
		Title: "Ambil isi halaman web", TitleKey: "planStepFetchPage",
		Detail: u, Kind: KindFetch, NeedsPermission: true,
	}
	p.Steps = append([]Step{fetch}, p.Steps...)
	return p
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
