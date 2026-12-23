# errand

A todo app for one person: lists, tasks and optional due dates, in one Go binary and one
SQLite file. [`Errand product spec.md`](Errand%20product%20spec.md) says how it behaves.

```sh
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o errand .
./errand -addr 127.0.0.1:8080 -db errand.db
```

> [!NOTE]
> **There is no sign-in.** Anyone who can reach Errand can read and change your tasks, so
> keep it on localhost or a private network such as Tailscale.
>
> Errand answers only to `localhost`, to IP addresses and to names you allow. Any other
> name gets a 421 error. This stops DNS rebinding, where a website points its own name at
> your computer so that your browser lets it into Errand, even when Errand listens only on
> `127.0.0.1`. To open Errand by another name, such as its Tailscale one, allow it:
>
> ```sh
> ./errand -hosts errand.example.ts.net
> ```
>
> For more than one name, put commas between them, without spaces.

## Tests

```sh
go test ./...

pip install playwright && playwright install chromium webkit
python3 browser_test.py         # or only some: python3 browser_test.py webkit B3 B6
```

## Files

| File | What it holds |
| --- | --- |
| `main.go` | Flags, start and stop |
| `server.go` | Routes, actions and the page |
| `store.go` | The database, its schema and every query |
| `labels.go` | Names for dates, such as Tomorrow |
| `web/` | The template, `app.css`, `app.js`, and bevel 0.7.0, unchanged |
