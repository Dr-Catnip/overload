package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

const (
	MinWords    = 150
	TargetWords = 300
	MaxWords    = 450
)

type Config struct {
	In         string
	Web        bool
	Workers    int
	Guards     int
	ChunkOnly  bool
	Host       string
	Model      string
	GuardModel string
	NoJudge    bool
	MinScore   int
	Out        string
}

type Chunk struct {
	ID    int
	Title string
	Text  string
}

type Result struct {
	ChunkID   int
	ChunkText string
	Answer    string
	Err       error
}

type QA struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

type Verdict struct {
	Grounded   int    `json:"grounded"`
	Correct    int    `json:"correct"`
	Standalone int    `json:"standalone"`
	Useful     int    `json:"useful"`
	Reason     string `json:"reason"`
}

type Checked struct {
	ChunkID int     `json:"chunk_id"`
	QA      QA      `json:"qa"`
	Verdict Verdict `json:"verdict"`
	OK      bool    `json:"-"`
	Stage   string  `json:"stage,omitempty"`
	Reason  string  `json:"reason,omitempty"`
}

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ChatRequest struct {
	Model    string    `json:"model"`
	Messages []Message `json:"messages"`
	Stream   bool      `json:"stream"`
	Format   string    `json:"format,omitempty"`
}

type ChatResponse struct {
	Message Message `json:"message"`
	Error   string  `json:"error"`
}

var extAllowed = []string{".pdf", ".txt"}

var (
	paraSplit   = regexp.MustCompile(`\n\s*\n`)
	hyphenBreak = regexp.MustCompile(`(\w)-[ \t]*\n[ \t]*(\w)`)
	singleNL    = regexp.MustCompile(`([^\n])\n([^\n])`)
	manySpaces  = regexp.MustCompile(` {2,}`)
)

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "Error: %v\n", err)
	os.Exit(1)
}

func flagParse() (*Config, error) {
	in := flag.String("in", "", "input file or URL")
	web := flag.Bool("web", false, "treat input as a website (for web scraping)")
	workers := flag.Int("workers", 1, "number of workers generating the dataset")
	guards := flag.Int("guards", 1, "number of guards checking dataset quality")
	chunkOnly := flag.Bool("chunkOnly", false, "dry run: print the chunks and exit")
	host := flag.String("host", "http://localhost:11434", "Ollama host")
	model := flag.String("model", "", "Ollama model to use")
	guardModel := flag.String("guardModel", "", "model the guards use (defaults to -model)")
	noJudge := flag.Bool("noJudge", false, "skip AI judgement in guards")
	minScore := flag.Int("minScore", 4, "score (1-5) every category must reach to pass")
	out := flag.String("out", "dataset.json", "where to save the kept Q&A pairs")
	flag.Parse()

	var problems []error
	if *workers < 1 {
		problems = append(problems, errors.New("-workers must be at least 1"))
	}
	if *guards < 1 {
		problems = append(problems, errors.New("-guards must be at least 1"))
	}
	if *minScore < 1 || *minScore > 5 {
		problems = append(problems, errors.New("-minScore must be between 1 and 5"))
	}
	if *guardModel == "" {
		*guardModel = *model
	}

	return &Config{
		In: *in, Web: *web, Workers: *workers, Guards: *guards,
		ChunkOnly: *chunkOnly, Host: strings.TrimRight(*host, "/"), Model: *model,
		GuardModel: *guardModel, NoJudge: *noJudge, MinScore: *minScore,
		Out: *out,
	}, errors.Join(problems...)
}

func getFileInput() (string, error) {
	fmt.Print("Location/site : ")

	scanner := bufio.NewScanner(os.Stdin)
	if scanner.Scan() {
		text := strings.Trim(strings.TrimSpace(scanner.Text()), `"'`)
		if text != "" {
			return text, nil
		}
	} else if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("error reading input: %w", err)
	}

	return "", errors.New("no input provided")
}

func getTextType(in string) (string, error) {
	ext := strings.ToLower(filepath.Ext(in))
	if slices.Contains(extAllowed, ext) {
		return ext, nil
	}
	return "", fmt.Errorf("unsupported file type %q (supported: %s)", ext, strings.Join(extAllowed, ", "))
}

func readTxt(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func readPdf(path string) (string, error) {
	bin, err := exec.LookPath("pdftotext")
	if err != nil {
		return "", errors.New("pdftotext not found, install poppler (brew install poppler / apt install poppler-utils / winget install oschwartz10612.Poppler)")
	}

	var out, stderr bytes.Buffer
	cmd := exec.Command(bin, "-enc", "UTF-8", "-nopgbrk", path, "-")
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("pdftotext failed: %v: %s", err, strings.TrimSpace(stderr.String()))
	}

	text := out.String()
	if strings.TrimSpace(text) == "" {
		return "", errors.New("pdf has no text layer (probably a scanned image, needs OCR)")
	}
	return text, nil
}

func locally(config Config) (string, error) {
	info, err := os.Stat(config.In)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s is a folder, not a file", config.In)
	}

	fileType, err := getTextType(config.In)
	if err != nil {
		return "", err
	}

	switch fileType {
	case ".txt":
		return readTxt(config.In)
	case ".pdf":
		return readPdf(config.In)
	}
	return "", fmt.Errorf("no reader for %s", fileType)
}

func isURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func load(config Config) (string, error) {
	if config.Web || isURL(config.In) {
		return "", errors.New("web scraping not supported yet")
	}
	return locally(config)
}

func cleanText(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.NewReplacer("\u00a0", " ", "\t", " ", "\f", "\n\n").Replace(text)
	text = hyphenBreak.ReplaceAllString(text, "$1$2")
	text = singleNL.ReplaceAllString(text, "$1 $2")
	text = manySpaces.ReplaceAllString(text, " ")
	return text
}

func isHeading(p string) bool {
	if strings.HasPrefix(p, "===") || strings.HasPrefix(p, "#") {
		return true
	}
	words := len(strings.Fields(p))
	return words <= 10 && !strings.HasSuffix(p, ".") &&
		!strings.HasSuffix(p, "?") && !strings.HasSuffix(p, "!")
}

func hardCut(text string, max int) []string {
	words := strings.Fields(text)
	var parts []string
	for len(words) > max {
		cut := max
		for i := max; i > max-50; i-- {
			if strings.HasSuffix(words[i-1], ",") {
				cut = i
				break
			}
		}
		parts = append(parts, strings.Join(words[:cut], " "))
		words = words[cut:]
	}
	return append(parts, strings.Join(words, " "))
}

func chunking(text string) []Chunk {
	text = cleanText(text)

	var chunks []Chunk
	var txt []string
	cur := 0

	flush := func() {
		var carry []string
		if len(txt) > 1 && isHeading(txt[len(txt)-1]) {
			carry = txt[len(txt)-1:]
			txt = txt[:len(txt)-1]
		}
		if len(txt) > 0 {
			chunks = append(chunks, Chunk{ID: len(chunks), Text: strings.Join(txt, "\n\n")})
		}
		txt = carry
		cur = 0
		for _, c := range carry {
			cur += len(strings.Fields(c))
		}
	}

	var paras []string
	for _, p := range paraSplit.Split(text, -1) {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if len(strings.Fields(p)) > MaxWords {
			paras = append(paras, hardCut(p, MaxWords)...)
		} else {
			paras = append(paras, p)
		}
	}

	for _, para := range paras {
		words := len(strings.Fields(para))

		onlyHeading := len(txt) == 1 && isHeading(txt[0])
		if cur > 0 && cur+words > MaxWords && !onlyHeading {
			flush()
		}
		txt = append(txt, para)
		cur += words

		if cur >= TargetWords {
			flush()
		}
	}

	if cur > 0 && cur < MinWords && len(chunks) > 0 {
		last := &chunks[len(chunks)-1]
		last.Text += "\n\n" + strings.Join(txt, "\n\n")
		txt = nil
	}
	flush()

	return chunks
}

type tagsResponse struct {
	Models []struct {
		Name string `json:"name"`
	} `json:"models"`
}

type pullProgress struct {
	Status    string `json:"status"`
	Total     int64  `json:"total"`
	Completed int64  `json:"completed"`
	Error     string `json:"error"`
}

func hasModel(ctx context.Context, host, model string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, host+"/api/tags", nil)
	if err != nil {
		return false, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, fmt.Errorf("is ollama running? %w", err)
	}
	defer resp.Body.Close()

	var tags tagsResponse
	if err := json.NewDecoder(resp.Body).Decode(&tags); err != nil {
		return false, err
	}
	want := model
	if !strings.Contains(want, ":") {
		want += ":latest"
	}
	for _, m := range tags.Models {
		if m.Name == want || m.Name == model {
			return true, nil
		}
	}
	return false, nil
}

func pullModel(ctx context.Context, host, model string) error {
	body, _ := json.Marshal(map[string]any{"model": model, "stream": true})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, host+"/api/pull", bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("is ollama running? %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("ollama said %s: %s", resp.Status, b)
	}

	scanner := bufio.NewScanner(resp.Body)
	last := ""
	for scanner.Scan() {
		var p pullProgress
		if err := json.Unmarshal(scanner.Bytes(), &p); err != nil {
			continue
		}
		if p.Error != "" {
			return errors.New(p.Error)
		}
		line := p.Status
		if p.Total > 0 {
			line = fmt.Sprintf("%s %d%%", p.Status, p.Completed*100/p.Total)
		}
		if line != last {
			fmt.Printf("\r  %s: %-50s", model, line)
			last = line
		}
	}
	fmt.Println()
	return scanner.Err()
}

func ensureModel(ctx context.Context, host, model string) error {
	ok, err := hasModel(ctx, host, model)
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	fmt.Printf("model %q not found, downloading it...\n", model)
	return pullModel(ctx, host, model)
}

func askOllama(ctx context.Context, host, model, prompt string) (string, error) {
	body, err := json.Marshal(ChatRequest{
		Model:    model,
		Messages: []Message{{Role: "user", Content: prompt}},
		Stream:   false,
		Format:   "json",
	})
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		host+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("is ollama running? %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("ollama said %s: %s", resp.Status, b)
	}

	var out ChatResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	if out.Error != "" {
		return "", errors.New(out.Error)
	}
	return out.Message.Content, nil
}

func buildPrompt(c Chunk) string {
	return fmt.Sprintf(`Read the text below and write 3 question-answer pairs about it.
Reply ONLY with JSON like: {"pairs":[{"question":"...","answer":"..."}]}

TEXT:
%s`, c.Text)
}

func worker(ctx context.Context, id int, config Config,
	jobs <-chan Chunk, out chan<- Result, wg *sync.WaitGroup) {
	defer wg.Done()

	for c := range jobs {
		answer, err := askOllama(ctx, config.Host, config.Model, buildPrompt(c))
		if err != nil {
			err = fmt.Errorf("worker %d, chunk %d: %w", id, c.ID, err)
		}
		out <- Result{ChunkID: c.ID, ChunkText: c.Text, Answer: answer, Err: err}
	}
}

func buildGuardPrompt(chunkText string, qa QA) string {
	return fmt.Sprintf(`You are a strict quality judge for a question-answer dataset.
Grade the PAIR using ONLY the SOURCE TEXT. Do not use outside knowledge.

Score each from 1 (bad) to 5 (excellent):
- grounded: the answer is fully supported by the source text.
- correct: the answer is factually right and fully answers the question.
- standalone: the question makes sense without seeing the text (no "according to the passage", "in this text", etc).
- useful: the pair teaches something worth knowing, not trivia about layout or wording.

Rules:
- Be harsh. If unsure, give the lower score.
- "reason" is ONE short sentence explaining the lowest score.
- Reply ONLY with JSON in exactly this shape:
{"grounded":0,"correct":0,"standalone":0,"useful":0,"reason":"..."}

SOURCE TEXT:
"""
%s
"""

PAIR:
Question: %s
Answer: %s`, chunkText, qa.Question, qa.Answer)
}

type seenSet struct {
	mu sync.Mutex
	m  map[string]bool
}

func (s *seenSet) add(q string) bool {
	key := strings.ToLower(strings.Join(strings.Fields(q), " "))
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m[key] {
		return false
	}
	s.m[key] = true
	return true
}

func ruleCheck(qa QA) string {
	q, a := strings.TrimSpace(qa.Question), strings.TrimSpace(qa.Answer)
	switch {
	case len(strings.Fields(q)) < 5:
		return "question too short"
	case !strings.HasSuffix(q, "?"):
		return "question has no ?"
	case a == "":
		return "empty answer"
	case strings.EqualFold(q, a):
		return "answer copies question"
	}
	return ""
}

func inRange(v Verdict) bool {
	for _, s := range []int{v.Grounded, v.Correct, v.Standalone, v.Useful} {
		if s < 1 || s > 5 {
			return false
		}
	}
	return true
}

func passes(v Verdict, min int) bool {
	return v.Grounded >= min && v.Correct >= min &&
		v.Standalone >= min && v.Useful >= min
}

func guard(ctx context.Context, id int, config Config, seen *seenSet,
	in <-chan Result, out chan<- Checked, wg *sync.WaitGroup) {
	defer wg.Done()

	for r := range in {
		if r.Err != nil {
			out <- Checked{ChunkID: r.ChunkID, Stage: "worker", Reason: r.Err.Error()}
			continue
		}

		var parsed struct {
			Pairs []QA `json:"pairs"`
		}
		if err := json.Unmarshal([]byte(r.Answer), &parsed); err != nil {
			out <- Checked{ChunkID: r.ChunkID, Stage: "rule", Reason: "broken JSON from worker"}
			continue
		}

		for _, qa := range parsed.Pairs {
			if why := ruleCheck(qa); why != "" {
				out <- Checked{ChunkID: r.ChunkID, QA: qa, Stage: "rule", Reason: why}
				continue
			}
			if !seen.add(qa.Question) {
				out <- Checked{ChunkID: r.ChunkID, QA: qa, Stage: "rule", Reason: "duplicate question"}
				continue
			}
			if config.NoJudge {
				out <- Checked{ChunkID: r.ChunkID, QA: qa, OK: true}
				continue
			}

			raw, err := askOllama(ctx, config.Host, config.GuardModel, buildGuardPrompt(r.ChunkText, qa))
			if err != nil {
				out <- Checked{ChunkID: r.ChunkID, QA: qa, Stage: "judge",
					Reason: fmt.Sprintf("guard %d: %v", id, err)}
				continue
			}
			var v Verdict
			if err := json.Unmarshal([]byte(raw), &v); err != nil || !inRange(v) {
				out <- Checked{ChunkID: r.ChunkID, QA: qa, Stage: "judge", Reason: "bad judge output"}
				continue
			}
			if !passes(v, config.MinScore) {
				out <- Checked{ChunkID: r.ChunkID, QA: qa, Verdict: v, Stage: "judge",
					Reason: fmt.Sprintf("g=%d c=%d s=%d u=%d: %s",
						v.Grounded, v.Correct, v.Standalone, v.Useful, v.Reason)}
				continue
			}
			out <- Checked{ChunkID: r.ChunkID, QA: qa, Verdict: v, OK: true}
		}
	}
}

func main() {
	config, err := flagParse()
	if err != nil {
		fatal(err)
	}
	if config.In == "" {
		in, err := getFileInput()
		if err != nil {
			fatal(err)
		}
		config.In = in
	}

	content, err := load(*config)
	if err != nil {
		fatal(err)
	}

	fmt.Printf("loaded %d characters\n", len(content))
	chunks := chunking(content)
	fmt.Printf("made %d chunks\n", len(chunks))

	if config.ChunkOnly {
		for _, c := range chunks {
			fmt.Printf("--- chunk %d (%d words) ---\n%s\n\n", c.ID, len(strings.Fields(c.Text)), c.Text)
		}
		return
	}

	if config.Model == "" {
		fatal(errors.New("-model is required (e.g. -model gemma3)"))
	}

	ctx := context.Background()
	for _, m := range []string{config.Model, config.GuardModel} {
		if err := ensureModel(ctx, config.Host, m); err != nil {
			fatal(fmt.Errorf("getting model %s: %w", m, err))
		}
	}

	jobs := make(chan Chunk)
	results := make(chan Result)
	checked := make(chan Checked)

	var wg sync.WaitGroup
	for i := 1; i <= config.Workers; i++ {
		wg.Add(1)
		go worker(ctx, i, *config, jobs, results, &wg)
	}

	seen := &seenSet{m: map[string]bool{}}
	var guardWG sync.WaitGroup
	for i := 1; i <= config.Guards; i++ {
		guardWG.Add(1)
		go guard(ctx, i, *config, seen, results, checked, &guardWG)
	}

	go func() {
		for _, c := range chunks {
			jobs <- c
		}
		close(jobs)
	}()

	go func() {
		wg.Wait()
		close(results)
	}()

	go func() {
		guardWG.Wait()
		close(checked)
	}()

	kept := []QA{}
	rejected := []Checked{}
	ruleRej, judgeRej, workerErr := 0, 0, 0

	for c := range checked {
		if c.OK {
			kept = append(kept, c.QA)
			continue
		}
		rejected = append(rejected, c)
		switch c.Stage {
		case "rule":
			ruleRej++
		case "judge":
			judgeRej++
		default:
			workerErr++
		}
	}

	rejPath := rejectedPath(config.Out)
	if err := writeJSON(config.Out, kept); err != nil {
		fatal(err)
	}
	if err := writeJSON(rejPath, rejected); err != nil {
		fatal(err)
	}

	fmt.Printf("kept %d · rule-rejected %d · judge-rejected %d · worker errors %d\n",
		len(kept), ruleRej, judgeRej, workerErr)
	fmt.Printf("saved %s and %s\n", config.Out, rejPath)
}

func writeJSON(path string, v any) error {
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func rejectedPath(out string) string {
	ext := filepath.Ext(out)
	if ext == "" {
		ext = ".json"
	}
	return strings.TrimSuffix(out, filepath.Ext(out)) + ".rejected" + ext
}
