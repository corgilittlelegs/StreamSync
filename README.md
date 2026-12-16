# StreamSync — Automated IPTV Playlist Validator & Dashboard

Automated, config-driven Go pipeline that pulls IPTV playlists (starting with **Punjabi** and **Hindi** from `iptv-org`), validates streams via two-stage checks (async HTTP/HLS + `ffprobe`), groups channels cleanly by `<Language> - <Category>`, and publishes both a permanent `playlist.m3u` URL and a minimalist static dashboard on **GitHub Pages**.

## Permanent URLs (Once Deployed to GitHub Pages)
- **TV M3U Player URL:** `https://<username>.github.io/<repo>/playlist.m3u`
- **Web Dashboard:** `https://<username>.github.io/<repo>/`

## Setup on GitHub (Free)
1. Push this directory to a **public** GitHub repository (required for free GitHub Pages).
2. In GitHub: **Settings → Pages → Build and deployment → Source**, select **GitHub Actions**.
3. Run **Actions → Sync IPTV Playlist → Run workflow** once (or push a change to `main`).

## Managing Playlists from the Web Dashboard (Optional)
Anyone visiting the public URL sees a read-only dashboard. To add, toggle, or reorder playlist URLs directly from the **Manage Sources** tab:
1. In GitHub: **Settings → Developer settings → Personal access tokens → Fine-grained tokens → Generate new token**.
2. Set **Repository access** to **Only select repositories** → pick this IPTV repo.
3. Under **Repository permissions**, grant only:
   - **Contents:** Read and write
   - **Actions:** Read and write
4. Open your dashboard → **Manage Sources → Connect Token** → enter `owner/repo` and paste the token. It stays only in your browser's `localStorage` and can be cleared anytime via **Lock / Clear**.

> **Privacy Note:** Because free GitHub Pages uses a public repository, only add public/free-to-air M3U playlists. Never commit paid or credentialed IPTV links.

## Local Run & Preview
```bash
go test ./...
go run ./cmd/iptv-sync --out-dir ./dist
python3 -m http.server 8080 --directory ./dist
```
Then open `http://localhost:8080/`.
