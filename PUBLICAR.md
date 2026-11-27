# Como publicar a biblioteca Go

O Go não estava instalado no computador onde a biblioteca foi escrita, então **ela ainda não foi compilada**. Antes de publicar:

1. Instale o Go 1.21 ou mais novo (https://go.dev/dl/).
2. Na pasta `sdk-go`: `go vet ./...` e `go test ./...` — os dois precisam passar.
3. Crie o repositório público `RTPySystems/rtcloud-go` no GitHub e envie esta pasta (a raiz do repositório é a pasta `sdk-go`).
4. Marque a versão: `git tag v1.0.0` e `git push origin v1.0.0`.
5. Em alguns minutos `go get github.com/RTPySystems/rtcloud-go@v1.0.0` já funciona, e a página aparece em https://pkg.go.dev.
