# Overload :3

[![CI](https://github.com/Dr-Catnip/overload/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Dr-Catnip/overload/actions/workflows/ci.yml)

Turn your notes, books and PDFs into a clean **question-answer dataset** using a local AI model through [Ollama](https://ollama.com). No cloud, no API keys.

```
your file → chunks → [workers make Q&A] → [guards check it] → dataset.json
```

## Features

- Smart chunking: splits by paragraph, keeps headings with their section, cuts giant paragraphs safely
- Cleans messy text: wrapped lines, hyphen splits (`photo-\nsynthesis`), weird spaces
- Parallel workers generate Q&A pairs with any Ollama model
- Two-step quality guards: fast rule checks, then an AI judge that scores every pair
- Rejected pairs are saved with the reason, so you can tune the quality
- Downloads the Ollama model for you if it's missing
- Reads `.txt` and `.pdf`

## Requirements

- [Ollama](https://ollama.com/download), running in the background
- For PDFs: `pdftotext` from Poppler
  - Windows: `winget install oschwartz10612.Poppler`
  - macOS: `brew install poppler`
  - Linux: `sudo apt install poppler-utils`

## Quick start

Download the file for your system from [Releases](../../releases), then:

```bash
./overload -in notes.pdf -model gemma3 -workers 2 -guards 2
```

Or install it with Go (1.22 or newer):

```bash
go install github.com/Dr-Catnip/overload/cmd/overload@latest
```

This puts an `overload` binary in your Go bin folder (`go env GOPATH` + `/bin`).

Or build it from a clone:

```bash
git clone https://github.com/Dr-Catnip/overload.git
cd overload
go build ./cmd/overload
```

That makes `overload` (or `overload.exe` on Windows) in the current folder. To build release files for every system, run `./build.sh` (or `.\build.ps1` on Windows); they land in `dist/`.

## Flags

| Flag | Default | What it does |
|---|---|---|
| `-in` | (asks you) | Input file (`.txt` or `.pdf`) |
| `-model` | required | Ollama model that writes the Q&A pairs |
| `-guardModel` | same as `-model` | Ollama model that judges the pairs |
| `-workers` | `1` | How many chunks are processed at once |
| `-guards` | `1` | How many judges run at once |
| `-minScore` | `4` | Score (1-5) every category must reach to be kept |
| `-noJudge` | `false` | Skip the AI judge, rules only (fast test run) |
| `-out` | `dataset.json` | Where to save the dataset |
| `-host` | `http://localhost:11434` | Ollama address |
| `-chunkOnly` | `false` | Just print the chunks and exit |

Tip: Ollama only runs a few requests at once (`OLLAMA_NUM_PARALLEL`), so start with 2 workers.

## Output

`dataset.json`:

```json
[
  {
    "question": "What process do plants use to turn sunlight into energy?",
    "answer": "Photosynthesis."
  }
]
```

`dataset.rejected.json` lists every dropped pair with its `stage` (`rule`, `judge` or `worker`) and `reason`.

The AI judge scores each pair 1 to 5 on:

- **grounded**: is the answer supported by the text?
- **correct**: is it actually right?
- **standalone**: does the question make sense on its own?
- **useful**: is it worth learning?

## Roadmap

- [x] Chunking and text cleanup
- [x] Worker pool + AI guards
- [x] PDF support (pdftotext)
- [x] Auto model download
- [ ] Pure-Go PDF fallback (no install needed)
- [ ] More languages (`-lang`)
- [ ] Web scraping
- [ ] Progress bar
- [ ] Ctrl+C saves what's done
- [ ] Retries when Ollama hiccups

## License

[MIT](LICENSE)
