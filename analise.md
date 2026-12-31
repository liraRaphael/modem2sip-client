# Análise: o que existe em `pstnxsip` e não existe em `modem2sip-client`

## Escopo e método

- **pstnxsip** (Python 3, 10 commits, branch `main`): gateway PSTN ↔ SIP escrito para Armbian em um H96 Mini. Arquivos principais: `pstnxsip.py`, `line.py`, `ip_phone.py`, `common.py`, além de `asterisk/`, `documents/`, `dial.wav`, `ringback.wav`, `LICENSE`.
- **modem2sip-client** (Go, branch `main` e `init`): reescrita mais modular do mesmo tipo de gateway, com pacotes `modem`, `at`, `sip`, `filter`, `bridge`, `api`, `config`. O README declara que ainda não foi testada com um CX93010 nem com um Asterisk reais.

A comparação é de funcionalidade e de artefatos, não de linha por linha. Li os READMEs e os arquivos Python por completo. No Go, li `modem/voice.go`, `at/at_fixed_line.go` e fiz buscas por palavra-chave nos demais arquivos. As ausências abaixo foram verificadas por busca (`grep`) no código Go, não por leitura integral de cada arquivo. Não executei nenhum dos dois projetos.

## Resumo

O `pstnxsip` tem várias funções de **usuário final e de operação** que o `modem2sip-client` não tem: gravação de chamadas, sons locais (discagem e toque de chamada), IVR de discagem, atendimento após N toques, suporte ao modem USR-5637 e documentação de instalação e de hardware. O Go é superior em **áudio e protocolo** (cancelamento de eco, redução de ruído, AGC, SRTP/TLS, transferência, meia-duplex), mas deixou de fora boa parte do que tornava o projeto Python utilizável de ponta a ponta.

## 1. Funcionalidades presentes só no `pstnxsip`

| # | Funcionalidade | Onde está no pstnxsip | Situação no modem2sip-client |
|---|---|---|---|
| 1 | **Gravação das chamadas em WAV** (entrada e saída), com nome `AAAAMMDD-HHMMSS_origem_to_destino.wav` | `common.py:101` (`RECORDING_ENABLED`), `pstnxsip.py:92-120` | Ausente. Nenhuma ocorrência de gravação ou `wave` no código Go. |
| 2 | **Áudio de discagem** (`dial.wav`) tocado para o ramal IP quando ele atende a chamada de saída, indicando que pode digitar o número | `pstnxsip.py:175`, `:245` | Ausente. O programa não gera áudio local. |
| 3 | **Tom de chamada** (`ringback.wav`) tocado ao chamador enquanto o ramal toca | `pstnxsip.py:230` | Ausente. Nenhum `ringback` no Go. A chamada de entrada só recebe o que o Asterisk envia (`183` com `CALL_EARLY_MEDIA`). |
| 4 | **IVR de discagem a partir do ramal IP**: coleta DTMF até `#`, valida número de 0 a 300 e faz `ATD` | `pstnxsip.py:177-188` | Ausente. Na `modem2sip`, a discagem só acontece quando o Asterisk envia `INVITE`. Pode ser intencional, já que o roteamento fica no Asterisk. |
| 5 | **Discagem pela linha com ramal** (`LOCAL_PBX` + `LINE_CAN_DIAL`): chamador da linha digita 4 dígitos começando com `1` | `pstnxsip.py:213-233`, `common.py:73-83` | Ausente. |
| 6 | **Atendimento após N toques** (`ANSWER_AFTER_RINGS`), para usar a linha como telefone paralelo | `pstnxsip.py:238-245`, `common.py:56` | Ausente. A `modem2sip` atende no `200 OK` ou, com opção, no `183`. |
| 7 | **Limite de duração da sessão** (180 s, `MAX_SESSION_DURATION`) com encerramento automático | `common.py:54`, `pstnxsip.py:137-139` | Ausente. Não há limite de duração na `bridge`. |
| 8 | **Suporte ao modem USR-5637** (`MM_USR`): comandos `AT+VSM=128,8000`, `AT+VGR=128`, fim de voz com `<DLE><ETX>` | `line.py:50-52`, `:68-70`, `common.py:62-64` | Ausente. O README da `modem2sip` restringe o suporte a comandos Conexant CX930xx. |
| 9 | **Código de país** (`AT+GCI=AE`) enviado na inicialização | `line.py:32`, `common.py:68` | Ausente. Sem `GCI` no Go. Pode fazer diferença em modems que dependem de país configurado. |
| 10 | **Desativação da detecção de silêncio** (`AT+VSD=128,0`) | `line.py:40`, `:148` | Ausente. Na `modem2sip` o evento de silêncio (`<DLE>s`) é lido em `modem/voice.go:36`, mas não encerra a chamada em `bridge/audio.go:122`. Vale verificar no hardware. |
| 11 | **Ajuste de ganho e duração de DTMF** (`AT+VGR`, `AT+VGT`, `AT+VTD=30`) | `line.py:45`, `:49`, `:52`, `:43` | Ausente. Sem esses comandos no Go, o modem fica com o ganho padrão, o que pode alterar o nível de áudio. |
| 12 | **Repetição do último pacote em underrun** (`<DLE>u`: envia o mesmo bloco duas vezes) | `line.py:229-231`, `:273-275` | Ausente. Em `modem/voice.go:225-260`, o código `u` cai no caso `VoiceOther` e nada é feito. |

## 2. Artefatos e documentação presentes só no `pstnxsip`

| # | Item | Observação |
|---|---|---|
| 14 | **Configuração de referência do Asterisk** (`asterisk/asterisk.conf`, `sip.conf`, `extensions.conf`, `modules.conf`) | A `modem2sip` cita `asterisk/` no README (linha 25 e `README-ptbr.md:25`), mas **a pasta não existe**. É uma inconsistência, não só uma ausência. |
| 15 | **Arquivo `todo.md`** citado no README da `modem2sip` (linha 9) | **Não existe** no repositório. A lista de validações pendentes está inacessível. |
| 16 | **Licença** (`LICENSE`) | `pstnxsip` tem. `modem2sip-client` **não tem arquivo de licença**. Sem ela, o código não tem permissão de uso explícita. |
| 17 | **Documentação de hardware e sistema** (instalação do Armbian no H96 Mini, `adb`, `armbian-config`, rede estática, teclado) | Só no `pstnxsip/README.md`, linhas 41-83. |
| 18 | **Instalação do Asterisk 16 LTS** e passos de limpeza de `/etc/asterisk/` | Só no `pstnxsip`, linhas 85-89. |
| 19 | **Serviço systemd** (`pstnxsip.service`, comandos `enable`, `status`, `journalctl`) | Só no `pstnxsip`, linhas 109-139. A `modem2sip` não documenta execução como serviço. |
| 20 | **Documentos técnicos**: datasheets do CX93010 e do USR-5637, referência de comandos AT, PDF `DESIGN AND IMPLEMENTATION SIP VOIP.pdf`, `ModemTablesFromPDF.txt` | Pasta `documents/` só no `pstnxsip`. |
| 21 | **Áudios de sistema** (`dial.wav`, `ringback.wav`) | Ligados aos itens 2 e 3. |
| 22 | **Log em arquivo** (`PSTNXSIP_DEBUG_FILE` gera `debug-AAAAMMDD-HHMMSS.log`) e scripts `debug/` e `undebug.bat` | A `modem2sip` loga com zap para stderr, sem opção de arquivo. Os scripts `.bat` são específicos do `pstnxsip` e não precisam ser portados. |
| 23 | **README em inglês e português** | O `modem2sip` tem os dois. O `pstnxsip` tem só inglês. Esse item favorece a `modem2sip`. |

## 3. O que o `modem2sip-client` tem a mais (para contexto)

Não entra na lista de faltas, mas explica por que a comparação pende para o Go em outros pontos:

- Cancelamento de eco adaptativo, supressão de eco residual com ruído de conforto, redução de ruído espectral, AGC e filtro passa-altas (`filter/`). O `pstnxsip` só tem um mute simples, desativado no `config`.
- Meia-duplex (`CALL_DUPLEX=half`) e transferência por flash (`CALL_TRANSFER_ENABLED`).
- Codecs PCMA e PCMU, SRTP com SDES, SIP sobre TLS e TCP, RFC 2833 e SIP INFO.
- Configuração por variáveis de ambiente com validação e API HTTP para comandos AT, com autenticação por token.
- Testes unitários em vários pacotes (`*_test.go`). O `pstnxsip` não tem testes.

## 4. Recomendações

1. **Itens de maior impacto para usar no dia a dia:** gravação (1), tons locais (2 e 3), limite de sessão (7) e suporte ao USR-5637 (8), caso ele faça parte do plano.
2. **Itens de áudio a verificar no hardware real**, já que o `modem2sip` ainda não rodou com um CX93010: repetição em underrun (12), ganho e duração de DTMF (11), e detecção de silêncio (10).
3. **Correções de repositório, sem código:** restaurar `asterisk/` e `todo.md`, adicionar um `LICENSE` ao `modem2sip-client` e, se fizer sentido, portar a documentação de instalação do `pstnxsip`.
4. Decidir se IVR e discagem pela linha (4 e 5) são necessários. Se o roteamento ficar no Asterisk, esses itens podem ficar de fora.

## Limitações desta análise

- Não executei nenhum dos dois projetos nem os testes.
- As ausências foram verificadas por busca de palavras-chave (`grep`). Se a `modem2sip` implementar algo com outro nome, pode haver falso negativo. Os itens 1, 3, 9, 11 e 12 são os que mais merecem uma confirmação por leitura direta.
- Não comparei a qualidade de áudio dos dois, só a presença de funcionalidades.
