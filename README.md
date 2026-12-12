# rtcloud-go

Biblioteca oficial da **[RTCloud](https://rtcloud.com.br)** para Go. Aplicações, arquivos, variáveis, snapshots, bancos de dados, Blob Storage e equipes pela API pública — só com a biblioteca padrão.

```bash
go get github.com/RTPySystems/rtcloud-go@v1.2.0
```

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/RTPySystems/rtcloud-go"
)

func main() {
	rt, err := rtcloud.New("") // vazio = lê RTCLOUD_API_KEY
	if err != nil {
		log.Fatal(err)
	}
	ctx := context.Background()

	apps, err := rt.Apps.List(ctx)
	if err != nil {
		log.Fatal(err)
	}
	for _, a := range apps {
		fmt.Println(a.Name, a.Online)
	}

	// buscar texto em todos os arquivos
	r, err := rt.Files.Search(ctx, "meu-bot", "DISCORD_TOKEN", rtcloud.SearchOptions{Ext: "go"})
	if err == nil {
		fmt.Println(r.Total, "ocorrências")
	}

	// convidar alguém para a equipe, com data para sair
	if equipes, err := rt.Teams.List(ctx); err == nil && len(equipes) > 0 {
		_, _ = rt.Teams.Invite(ctx, equipes[0].ID, rtcloud.TeamInvite{Email: "ana@exemplo.com", Role: "developer", ExpiresAt: "2026-12-31"})
	}

	// guardar um arquivo no Blob
	if foto, err := rt.Blob.UploadFile(ctx, "logo.png", rtcloud.BlobUpload{Folder: "site"}); err == nil {
		fmt.Println(*foto.URL)
	}

	// reiniciar
	if err := rt.Apps.Restart(ctx, "meu-bot"); err != nil {
		log.Fatal(err)
	}
}
```

A chave pode ir em `rtcloud.New("rtc_…")` ou na variável de ambiente `RTCLOUD_API_KEY`. Chaves do servidor MCP (`rtm_`) são recusadas.

Erros da API chegam como `*rtcloud.Error` (`Status`, `Code`, `Message`); `rtcloud.IsNotFound(err)` responde o caso mais comum, e `rtcloud.HasCode(err, "OBJECT_BUSY")` qualquer outro.

A biblioteca repete sozinha o 503 de atualização da RTCloud (por até 5 minutos) e o 429 em leituras.

[Documentação](https://docs.rtcloud.com.br/sdk-go) · [Referência no pkg.go.dev](https://pkg.go.dev/github.com/RTPySystems/rtcloud-go) · [API pública](https://docs.rtcloud.com.br/referencia-api) · Licença MIT.
