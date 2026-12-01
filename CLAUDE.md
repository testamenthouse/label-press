# Label Press

Prints a label for every bag in a roaster's Shopify orders. One Go program (standard library only) serving one `index.html` (plain JavaScript, no build step). It runs on a Raspberry Pi or in Docker on the roaster's own network.

Read [SPEC.md](SPEC.md) before changing anything. It says how each part works, what has not been proven on real hardware, and the design rules. [README.md](README.md) is the guide for roasters.

## Commands

```sh
go vet ./... && go test ./...
go run .                          # http://127.0.0.1:8737, saves to ./data
docker compose up -d --build      # the same, the way roasters run it
python3 dev/mock_shopify.py       # a stand-in Shopify; see its docstring and SPEC.md
```

## Rules

- **Local network only.** Label Press is never deployed to a web host, a cloud server or anything the internet can reach, and nothing here should make that easier. No hosting configs, no public-facing defaults. The Docker port stays published to `127.0.0.1`.
- **This is a public repository.** Nothing in it names a person, a store, a home network or a path on somebody's computer. No attributions and no quotes: write a decision as a plain rule in SPEC.md. Example addresses are made up (`192.168.1.50`, `labels.local`).
- **Never commit `data/`.** It holds a store's Shopify connection. Test against a throwaway `LABEL_PRESS_DATA` folder.
- **Test against the stand-ins in `dev/`.** Do not send jobs to a real printer or change a real store to see what happens.
- **No dependencies.** Go's standard library only; no JavaScript libraries; no build step for the page.
- **Plain words on screen**, for people who are not technical. No explanation text in the page: labels, buttons, and only what reports something. How-to goes in README.md.
- **Every removal asks first.**
- **Port 8737 is fixed** under Docker; the Shopify setup steps depend on it.
- **Keep the docs true.** A change in behavior updates SPEC.md in the same change, and README.md when a roaster would notice. Say plainly what was tested and how.
