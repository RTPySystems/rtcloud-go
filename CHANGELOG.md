# Changelog

## v1.2.0

- **Equipes:** `Teams.List`, `Get`, `Update`, `AddApps`, `RemoveApps`, `AddDatabases`, `RemoveDatabases`, `Invite`, `UpdateMember` e `RemoveMember`. O convite aceita data para sair e alertas por e-mail.
- **Blob Storage:** `Blob.List`, `All`, `Get`, `Upload`, `UploadFile`, `UploadBytes`, `Update`, `Link`, `Copy`, `Move`, `Delete` e `DeleteMany`, mais `Blob.Shares` e `Blob.Rules`. Um arquivo acima de 32 MB vai em partes sozinho.
- **Downloads do Blob:** `Blob.Stats` traz o espaço usado e os downloads por link, hoje e em cada dia do mês.
- **Códigos de erro:** `rtcloud.HasCode(err, "OBJECT_BUSY")` responde qualquer código da API.
- **Conexões de saída:** `Network.Outbound` mostra com quem a aplicação falou nos últimos 15 minutos.
- **Aplicações:** `Apps.StatusAll`, `Apps.Metrics` e `Apps.Deployments`. Nos bancos, `Databases.Metrics`.
- **Correção:** `Apps.Commit` espera até 10 minutos. Antes, um pacote grande podia cair no limite de 1 minuto.

## v1.1.0 — 01/12/2026

- **Endereço novo da API:** a biblioteca fala com `https://api.rtcloud.com.br/v1`, o endereço oficial — o endereço antigo (rtcloud.com.br/api/v1) saiu de circulação em 01/12/2026, por isso a v1.0.0 parou de funcionar. Se `WithBaseURL` ou `RTCLOUD_API_URL` ainda tiverem o endereço antigo, a biblioteca usa o novo sozinha.

## v1.0.0 — 27/11/2026

- Primeira versão: aplicações, arquivos (com busca), variáveis, snapshots, monitor, relatórios do site, domínio, bancos e equipes.
