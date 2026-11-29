# Publicar uma versão nova

A biblioteca já está pública em [RTPySystems/rtcloud-go](https://github.com/RTPySystems/rtcloud-go) e no [pkg.go.dev](https://pkg.go.dev/github.com/RTPySystems/rtcloud-go). Este guia é só para as próximas versões.

1. Atualize a constante `Version` em `rtcloud.go` e registre as mudanças no `CHANGELOG.md`.
2. Rode `go vet ./...` e `go test ./...` — os dois precisam passar.
3. Commite, marque a versão e envie:

```bash
git tag v1.0.1
git push origin main v1.0.1
```

4. Crie a release no GitHub com as notas do changelog. Em alguns minutos o `go get github.com/RTPySystems/rtcloud-go@v1.0.1` já funciona.

A tag `v1.0.0` já existe e não deve ser movida nem apagada. Mudança que quebra quem já usa vira `v2.0.0`.
