# rtcloud-go

Biblioteca oficial da **[RTCloud](https://rtcloud.com.br)** para Go. Aplicações, arquivos, variáveis, snapshots, bancos de dados e equipes pela API pública — só com a biblioteca padrão.

```bash
go get github.com/RTPySystems/rtcloud-go@v1.0.0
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

	// reiniciar
	if err := rt.Apps.Restart(ctx, "meu-bot"); err != nil {
		log.Fatal(err)
	}
}
```

A chave pode ir em `rtcloud.New("rtc_…")` ou na variável de ambiente `RTCLOUD_API_KEY`. Chaves do servidor MCP (`rtm_`) são recusadas.

Erros da API chegam como `*rtcloud.Error` (`Status`, `Code`, `Message`); `rtcloud.IsNotFound(err)` responde o caso mais comum.

A biblioteca repete sozinha o 503 de atualização da RTCloud (por até 5 minutos) e o 429 em leituras.

[Documentação](https://docs.rtcloud.com.br/sdk-go) · [Referência no pkg.go.dev](https://pkg.go.dev/github.com/RTPySystems/rtcloud-go) · [API pública](https://docs.rtcloud.com.br/referencia-api) · Licença MIT.
