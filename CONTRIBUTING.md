# Contributing

Thanks for helping with TRIMS.

## Before you start

For anything bigger than a small fix, open an issue first and say what you
want to change. It saves you from writing code we cannot take.

## Setting up

Follow [Development](README.md#development) in the README. You need Go 1.25 or
newer, Node 22 and Docker.

## Making a change

- Keep a pull request to one change, with a test when the change is in
  behaviour.
- Server: run `gofmt`, `go vet ./...` and `go test ./...` in `server/`.
- Web: run `npx tsc --noEmit` and `npm test` in `web/`.
- Write commit messages in the imperative ("Add folder filter"), and say why
  in the body when it is not obvious.
- Comments explain why the code is the way it is. Leave the history of a fix
  to the commit message.

## Licensing of contributions

By opening a pull request you agree that your change is licensed under the
license of the folder it touches: the AGPL-3.0, or the TRIMS Commercial
License for `ee` folders.

## Security problems

Please do not open a public issue. See [SECURITY.md](SECURITY.md).
