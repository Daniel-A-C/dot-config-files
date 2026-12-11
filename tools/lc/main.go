package main

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// ANSI 16-color palette (adapts cleanly to Dracula and any terminal theme)
type palette struct {
	rst   string
	bold  string
	dim   string
	red   string
	grn   string
	ylw   string
	blu   string
	mag   string
	cyn   string
	wht   string
	bblk  string
	bcyn  string
	bgrn  string
	bylw  string
	bmag  string
	bblu  string
}

func makePalette(noColor bool) palette {
	if noColor {
		return palette{}
	}
	return palette{
		rst:  "\033[0m",
		bold: "\033[1m",
		dim:  "\033[2m",
		red:  "\033[31m",
		grn:  "\033[32m",
		ylw:  "\033[33m",
		blu:  "\033[34m",
		mag:  "\033[35m",
		cyn:  "\033[36m",
		wht:  "\033[37m",
		bblk: "\033[90m",
		bgrn: "\033[92m",
		bylw: "\033[93m",
		bblu: "\033[94m",
		bmag: "\033[95m",
		bcyn: "\033[96m",
	}
}

type gitInfo struct {
	inRepo   bool
	branch   string
	dirty    bool
	statuses map[string]string // entry name -> status badge ("M", "+", "?", "D", "R", "●")
}

type entry struct {
	name       string
	isDir      bool
	isSymlink  bool
	isExec     bool
	isHidden   bool
	linkTarget string
	brokenLink bool
	size       int64
	itemCount  int // -1 if unreadable
	modTime    time.Time
	gitStatus  string
}

type config struct {
	showAll bool
	noClear bool
	noColor bool
	target  string
}

func isTTY(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func parseArgs(args []string) (config, bool) {
	cfg := config{
		target:  ".",
		noColor: os.Getenv("NO_COLOR") != "",
	}
	if !isTTY(os.Stdout) {
		cfg.noClear = true
		cfg.noColor = true
	}

	pathSet := false
	for _, arg := range args {
		switch arg {
		case "-a", "--all":
			cfg.showAll = true
		case "-n", "--no-clear":
			cfg.noClear = true
		case "--no-color":
			cfg.noColor = true
		case "--color":
			cfg.noColor = false
		case "-h", "--help":
			printHelp()
			return cfg, true
		default:
			if strings.HasPrefix(arg, "-") {
				// Support combined short flags like -an
				valid := true
				for _, ch := range arg[1:] {
					switch ch {
					case 'a':
						cfg.showAll = true
					case 'n':
						cfg.noClear = true
					default:
						valid = false
					}
				}
				if !valid {
					fmt.Fprintf(os.Stderr, "lc: unknown flag %q (try lc --help)\n", arg)
					os.Exit(1)
				}
			} else if !pathSet {
				cfg.target = arg
				pathSet = true
			}
		}
	}
	return cfg, false
}

func printHelp() {
	fmt.Print(`lc - clean, colorful directory listing with Nerd Font icons & git awareness

Usage:
  lc [flags] [path]

Flags:
  -a, --all        Show hidden files and directories
  -n, --no-clear   Do not clear the terminal before listing
  --no-color       Disable ANSI colors (also respects NO_COLOR)
  --color          Force ANSI colors even when piped
  -h, --help       Show this help message
`)
}

func getGitInfo(absDir string) gitInfo {
	info := gitInfo{statuses: make(map[string]string)}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	// Find repo root quickly
	rootCmd := exec.CommandContext(ctx, "git", "-C", absDir, "rev-parse", "--show-toplevel")
	rootOut, err := rootCmd.Output()
	if err != nil {
		return info
	}
	repoRoot := strings.TrimSpace(string(rootOut))
	if repoRoot == "" {
		return info
	}
	info.inRepo = true

	// Compute relative prefix of absDir inside repoRoot
	realAbs, err1 := filepath.EvalSymlinks(absDir)
	realRoot, err2 := filepath.EvalSymlinks(repoRoot)
	if err1 == nil && err2 == nil {
		absDir = realAbs
		repoRoot = realRoot
	}
	relPrefix, err := filepath.Rel(repoRoot, absDir)
	if err != nil || relPrefix == "." {
		relPrefix = ""
	} else {
		relPrefix = filepath.ToSlash(relPrefix) + "/"
	}

	statusCmd := exec.CommandContext(ctx, "git", "-C", absDir, "status", "--porcelain=v1", "--branch", "--untracked-files=normal")
	var out bytes.Buffer
	statusCmd.Stdout = &out
	if err := statusCmd.Run(); err != nil {
		return info
	}

	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	for _, line := range lines {
		if len(line) < 2 {
			continue
		}
		if strings.HasPrefix(line, "## ") {
			branchPart := strings.TrimPrefix(line, "## ")
			if strings.HasPrefix(branchPart, "No commits yet on ") {
				branchPart = strings.TrimPrefix(branchPart, "No commits yet on ")
			} else if strings.HasPrefix(branchPart, "Initial commit on ") {
				branchPart = strings.TrimPrefix(branchPart, "Initial commit on ")
			}
			if idx := strings.Index(branchPart, "..."); idx != -1 {
				branchPart = branchPart[:idx]
			}
			if idx := strings.Index(branchPart, " "); idx != -1 {
				branchPart = branchPart[:idx]
			}
			info.branch = branchPart
			continue
		}

		if len(line) < 4 {
			continue
		}
		info.dirty = true
		xy := line[:2]
		filePath := strings.TrimSpace(line[3:])
		// Handle renames: "old -> new"
		if idx := strings.Index(filePath, " -> "); idx != -1 {
			filePath = filePath[idx+4:]
		}
		filePath = strings.Trim(filePath, "\"")
		filePath = strings.TrimSuffix(filePath, "/")

		if relPrefix != "" {
			if !strings.HasPrefix(filePath, relPrefix) {
				continue
			}
			filePath = strings.TrimPrefix(filePath, relPrefix)
		}

		parts := strings.SplitN(filePath, "/", 2)
		topName := parts[0]
		isNested := len(parts) > 1

		badge := classifyGitXY(xy, isNested)
		if existing, ok := info.statuses[topName]; !ok || gitPriority(badge) > gitPriority(existing) {
			info.statuses[topName] = badge
		}
	}

	if info.branch == "" {
		info.branch = "HEAD"
	}
	return info
}

func classifyGitXY(xy string, isNested bool) string {
	if isNested {
		return "●"
	}
	x, y := xy[0], xy[1]
	switch {
	case xy == "??":
		return "?"
	case x == 'U' || y == 'U' || (x == 'A' && y == 'A') || (x == 'D' && y == 'D'):
		return "!"
	case x == 'D' || y == 'D':
		return "D"
	case x == 'R' || y == 'R':
		return "R"
	case y == 'M' || x == 'M':
		return "M"
	case x == 'A':
		return "+"
	default:
		return "●"
	}
}

func gitPriority(b string) int {
	switch b {
	case "!":
		return 6
	case "D":
		return 5
	case "M":
		return 4
	case "R":
		return 3
	case "+":
		return 2
	case "?":
		return 1
	case "●":
		return 1
	default:
		return 0
	}
}

func countDirItems(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return -1
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return -1
	}
	count := 0
	for _, n := range names {
		if !strings.HasPrefix(n, ".") {
			count++
		}
	}
	return count
}

func formatSize(b int64) string {
	const (
		KB = 1024
		MB = KB * 1024
		GB = MB * 1024
	)
	switch {
	case b >= GB:
		return fmt.Sprintf("%.1f G", float64(b)/float64(GB))
	case b >= MB:
		return fmt.Sprintf("%.1f M", float64(b)/float64(MB))
	case b >= KB:
		return fmt.Sprintf("%.1f K", float64(b)/float64(KB))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func sizeColor(b int64, p palette) string {
	const (
		KB = 1024
		MB = KB * 1024
	)
	switch {
	case b >= 100*MB:
		return p.bold + p.red
	case b >= MB:
		return p.ylw
	case b >= 10*KB:
		return p.grn
	default:
		return p.bblk
	}
}

func formatRelTime(t time.Time, now time.Time) (string, bool) {
	d := now.Sub(t)
	if d < 0 {
		return t.Format("Jan 02"), false
	}
	switch {
	case d < time.Minute:
		return "just now", true
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes())), true
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours())), true
	case d < 14*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24)), false
	case t.Year() == now.Year():
		return t.Format("Jan 02"), false
	default:
		return t.Format("Jan 2006"), false
	}
}

func iconAndColor(e entry, p palette) (string, string) {
	lower := strings.ToLower(e.name)

	if e.isDir {
		color := p.bold + p.bcyn
		if e.isHidden {
			color = p.dim + p.cyn
		}
		if e.isSymlink {
			return "\uf482", p.bblu // 
		}
		switch lower {
		case ".git":
			return "\ue702", p.dim + p.red // 
		case "node_modules":
			return "\ue718", p.dim + p.grn // 
		case "scripts", "bin":
			return "\uf489", color // 
		case "docs", "doc", "books":
			return "\uf02d", color // 
		case "test", "tests":
			return "\uf0c3", color // 
		case "src", "cmd", "pkg", "internal", "tools":
			return "\uf121", color // 
		case ".github", ".vscode", ".config":
			return "\ue615", color // 
		default:
			return "\uf07b", color // 
		}
	}

	if e.isSymlink {
		if e.brokenLink {
			return "\uf481", p.red // 
		}
		return "\uf481", p.bblu // 
	}

	// Special filenames
	switch lower {
	case "dockerfile", "docker-compose.yml", "docker-compose.yaml":
		return "\uf308", p.bcyn // 
	case "makefile", "justfile":
		return "\ue615", p.ylw // 
	case "license", "license.md", "license.txt":
		return "\uf2c2", p.ylw // 
	case "readme", "readme.md", "readme.txt":
		return "\uf02d", p.bylw // 
	case ".gitignore", ".gitmodules", ".gitattributes":
		return "\ue702", p.dim + p.red // 
	case ".zshrc", ".bashrc", ".bash_profile", ".zprofile":
		return "\uf489", p.grn // 
	case ".tmux.conf":
		return "\uf489", p.grn // 
	case "go.mod", "go.sum":
		return "\ue627", p.cyn // 
	case "package.json", "package-lock.json":
		return "\ue718", p.grn // 
	case "cargo.toml", "cargo.lock":
		return "\ue7a8", p.red // 
	}

	ext := strings.ToLower(filepath.Ext(e.name))
	var icon, color string

	switch ext {
	case ".go":
		icon, color = "\ue627", p.bcyn // 
	case ".py", ".pyw":
		icon, color = "\ue73c", p.ylw // 
	case ".rs":
		icon, color = "\ue7a8", p.red // 
	case ".js", ".mjs", ".cjs":
		icon, color = "\ue74e", p.bylw // 
	case ".ts", ".tsx":
		icon, color = "\ue628", p.bblu // 
	case ".jsx":
		icon, color = "\ue7ba", p.bcyn // 
	case ".sh", ".zsh", ".bash", ".fish":
		icon, color = "\uf489", p.bgrn // 
	case ".lua":
		icon, color = "\ue620", p.bblu // 
	case ".rb":
		icon, color = "\ue739", p.red // 
	case ".java":
		icon, color = "\ue738", p.red // 
	case ".c", ".h":
		icon, color = "\ue61e", p.bblu // 
	case ".cpp", ".cc", ".cxx", ".hpp":
		icon, color = "\ue61d", p.bblu // 
	case ".swift":
		icon, color = "\ue755", p.red // 
	case ".html", ".htm":
		icon, color = "\ue736", p.red // 
	case ".css", ".scss", ".sass":
		icon, color = "\ue749", p.bmag // 
	case ".md", ".markdown":
		icon, color = "\ue73e", p.bylw // 
	case ".json", ".yaml", ".yml", ".toml", ".ini", ".conf", ".cfg", ".env":
		icon, color = "\ue615", p.mag // 
	case ".lock":
		icon, color = "\uf023", p.bblk // 
	case ".zip", ".tar", ".gz", ".tgz", ".bz2", ".xz", ".7z", ".rar", ".dmg":
		icon, color = "\uf410", p.red // 
	case ".png", ".jpg", ".jpeg", ".gif", ".svg", ".webp", ".ico", ".bmp":
		icon, color = "\uf03e", p.bmag // 
	case ".mp3", ".wav", ".flac", ".m4a", ".ogg", ".aac":
		icon, color = "\uf001", p.mag // 
	case ".mp4", ".mov", ".mkv", ".avi", ".webm":
		icon, color = "\uf03d", p.mag // 
	case ".pdf":
		icon, color = "\uf1c1", p.red // 
	case ".db", ".sqlite", ".sqlite3", ".sql":
		icon, color = "\uf1c0", p.ylw // 
	case ".txt", ".log", ".csv":
		icon, color = "\uf15c", p.wht // 
	default:
		if e.isExec {
			icon, color = "\uf0e7", p.bold+p.bgrn // 
		} else {
			icon, color = "\uf15b", p.wht // 
		}
	}

	if e.isHidden {
		color = p.dim + p.bblk
	} else if e.isExec && ext != "" && !strings.HasPrefix(color, p.bold) {
		color = p.bgrn
	}
	return icon, color
}

func formatGitBadge(badge string, p palette) string {
	switch badge {
	case "M":
		return p.ylw + "M" + p.rst
	case "+":
		return p.bgrn + "+" + p.rst
	case "?":
		return p.bcyn + "?" + p.rst
	case "D":
		return p.red + "D" + p.rst
	case "R":
		return p.bmag + "R" + p.rst
	case "!":
		return p.bold + p.red + "!" + p.rst
	case "●":
		return p.ylw + "●" + p.rst
	default:
		return " "
	}
}

func shortenHome(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(os.PathSeparator)) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}

func pluralize(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

func main() {
	cfg, done := parseArgs(os.Args[1:])
	if done {
		return
	}

	absTarget, err := filepath.Abs(cfg.target)
	if err != nil {
		fmt.Fprintf(os.Stderr, "lc: %v\n", err)
		os.Exit(1)
	}

	fi, err := os.Stat(absTarget)
	if err != nil {
		fmt.Fprintf(os.Stderr, "lc: %v\n", err)
		os.Exit(1)
	}
	if !fi.IsDir() {
		fmt.Fprintf(os.Stderr, "lc: %s is not a directory\n", cfg.target)
		os.Exit(1)
	}

	dirEntries, err := os.ReadDir(absTarget)
	if err != nil {
		fmt.Fprintf(os.Stderr, "lc: %v\n", err)
		os.Exit(1)
	}

	p := makePalette(cfg.noColor)
	git := getGitInfo(absTarget)
	now := time.Now()

	var entries []entry
	hiddenSkipped := 0
	dirCount := 0
	fileCount := 0

	for _, de := range dirEntries {
		name := de.Name()
		isHidden := strings.HasPrefix(name, ".")
		if isHidden && !cfg.showAll {
			hiddenSkipped++
			continue
		}

		fullPath := filepath.Join(absTarget, name)
		linfo, err := os.Lstat(fullPath)
		if err != nil {
			continue
		}

		e := entry{
			name:      name,
			isHidden:  isHidden,
			isSymlink: linfo.Mode()&fs.ModeSymlink != 0,
			modTime:   linfo.ModTime(),
			size:      linfo.Size(),
			gitStatus: git.statuses[name],
		}

		if e.isSymlink {
			if target, err := os.Readlink(fullPath); err == nil {
				e.linkTarget = target
			}
			if tinfo, err := os.Stat(fullPath); err == nil {
				e.isDir = tinfo.IsDir()
				e.size = tinfo.Size()
				e.isExec = tinfo.Mode().IsRegular() && (tinfo.Mode().Perm()&0111 != 0)
			} else {
				e.brokenLink = true
			}
		} else {
			e.isDir = linfo.IsDir()
			e.isExec = linfo.Mode().IsRegular() && (linfo.Mode().Perm()&0111 != 0)
		}

		if e.isDir {
			dirCount++
			e.itemCount = countDirItems(fullPath)
		} else {
			fileCount++
		}

		entries = append(entries, e)
	}

	// Sort: directories first, then files; case-insensitive alphabetical within each group
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].isDir != entries[j].isDir {
			return entries[i].isDir
		}
		li, lj := strings.ToLower(entries[i].name), strings.ToLower(entries[j].name)
		if li != lj {
			return li < lj
		}
		return entries[i].name < entries[j].name
	})

	// Clear screen if interactive and not disabled
	if !cfg.noClear {
		fmt.Print("\033[H\033[2J\033[3J")
	}

	// --- Header Bar ---
	displayPath := shortenHome(absTarget)
	var header strings.Builder
	header.WriteString(p.bblk + "╭─ " + p.rst)
	header.WriteString(p.bcyn + "\uf07c " + p.bold + displayPath + p.rst)

	if git.inRepo {
		header.WriteString("  " + p.bblk + "│" + p.rst + "  ")
		header.WriteString(p.bmag + "\ue725 " + git.branch + p.rst)
		if git.dirty {
			header.WriteString(" " + p.ylw + "●" + p.rst)
		} else {
			header.WriteString(" " + p.bgrn + "✓" + p.rst)
		}
	}

	header.WriteString("  " + p.bblk + "│" + p.rst + "  ")
	header.WriteString(p.cyn + pluralize(dirCount, "dir", "dirs") + p.rst)
	header.WriteString(p.bblk + " · " + p.rst)
	header.WriteString(p.wht + pluralize(fileCount, "file", "files") + p.rst)
	if hiddenSkipped > 0 {
		header.WriteString(p.bblk + fmt.Sprintf(" (+%d hidden)", hiddenSkipped) + p.rst)
	}
	fmt.Println(header.String())

	if len(entries) == 0 {
		if hiddenSkipped > 0 {
			fmt.Printf("%s│%s  %s(only hidden items — run lca to view)%s\n", p.bblk, p.rst, p.bblk, p.rst)
		} else {
			fmt.Printf("%s│%s  %s(empty directory)%s\n", p.bblk, p.rst, p.bblk, p.rst)
		}
		fmt.Printf("%s╰─%s\n", p.bblk, p.rst)
		return
	}

	// Calculate max display width for name column and size column
	maxNameWidth := 0
	sizeLabels := make([]string, len(entries))
	maxSizeWidth := 0

	for i, e := range entries {
		w := utf8.RuneCountInString(e.name)
		if e.isDir {
			w++ // trailing /
		}
		if e.isSymlink && e.linkTarget != "" {
			w += 3 + utf8.RuneCountInString(e.linkTarget) // " → target"
		}
		if w > maxNameWidth {
			maxNameWidth = w
		}

		if e.isDir {
			if e.itemCount < 0 {
				sizeLabels[i] = "-"
			} else if e.itemCount == 0 {
				sizeLabels[i] = "empty"
			} else if e.itemCount == 1 {
				sizeLabels[i] = "1 item"
			} else {
				sizeLabels[i] = fmt.Sprintf("%d items", e.itemCount)
			}
		} else {
			sizeLabels[i] = formatSize(e.size)
		}
		if len(sizeLabels[i]) > maxSizeWidth {
			maxSizeWidth = len(sizeLabels[i])
		}
	}

	if maxNameWidth < 16 {
		maxNameWidth = 16
	}
	if maxNameWidth > 52 {
		maxNameWidth = 52
	}

	// Print rows
	for i, e := range entries {
		icon, color := iconAndColor(e, p)
		relTime, isRecent := formatRelTime(e.modTime, now)

		var row strings.Builder
		row.WriteString(p.bblk + "│" + p.rst + " ")

		if git.inRepo {
			row.WriteString(formatGitBadge(e.gitStatus, p) + " ")
		}

		row.WriteString(color + icon + p.rst + " ")

		// Name + optional slash / symlink target
		displayLen := utf8.RuneCountInString(e.name)
		row.WriteString(color + e.name + p.rst)
		if e.isDir {
			row.WriteString(p.bblk + "/" + p.rst)
			displayLen++
		}
		if e.isSymlink && e.linkTarget != "" {
			arrowColor := p.bblk
			targetColor := p.bblk
			if e.brokenLink {
				targetColor = p.red
			}
			row.WriteString(arrowColor + " → " + targetColor + e.linkTarget + p.rst)
			displayLen += 3 + utf8.RuneCountInString(e.linkTarget)
		}

		pad := maxNameWidth - displayLen + 3
		if pad < 2 {
			pad = 2
		}
		row.WriteString(strings.Repeat(" ", pad))

		// Size or dir item count (right-aligned)
		sLabel := sizeLabels[i]
		sPad := maxSizeWidth - len(sLabel)
		if sPad > 0 {
			row.WriteString(strings.Repeat(" ", sPad))
		}
		if e.isDir {
			row.WriteString(p.bblk + sLabel + p.rst)
		} else {
			row.WriteString(sizeColor(e.size, p) + sLabel + p.rst)
		}

		// Modified time
		row.WriteString("   ")
		if isRecent {
			row.WriteString(p.cyn + relTime + p.rst)
		} else {
			row.WriteString(p.bblk + relTime + p.rst)
		}

		fmt.Println(row.String())
	}

	fmt.Printf("%s╰─%s\n", p.bblk, p.rst)
}
