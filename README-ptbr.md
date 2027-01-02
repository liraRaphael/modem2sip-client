# modem2sip

Gateway entre uma linha telefônica e um servidor Asterisk, usando um modem de voz (Conexant CX93010) na porta serial. O programa é um ramal SIP:

- **Linha → Asterisk:** quando a linha toca, liga para `CALL_EXTENSION`, repassando número e nome de quem chamou, e atende a linha quando o Asterisk atende.
- **Asterisk → linha:** quando o Asterisk liga para o ramal, disca o número na linha.
- **API HTTP:** envia comandos AT ao modem e devolve a resposta bruta.

> **Situação:** testado apenas com modem e Asterisk simulados. Ainda não rodou com um CX93010 nem com um Asterisk reais. As validações pendentes estão no `todo.md`.

## Requisitos

- Go 1.27.2 ou superior.
- Modem de voz compatível com os comandos da Conexant CX930xx.
- Asterisk com PJSIP.

## Instalação

```bash
go build -o modem2sip .
cp model.env .env      # ajuste MODEM_PORTNAME, SIP_SERVER, SIP_USERNAME e SIP_PASSWORD
./modem2sip
```

No Asterisk, use como base os arquivos de [asterisk/](asterisk/).

## Configuração

Toda a configuração vem de variáveis de ambiente ou do arquivo `.env`; as variáveis do ambiente têm prioridade. O [model.env](model.env) lista todas, com os padrões e uma explicação curta de cada uma. Valores fora da faixa impedem a inicialização, com uma mensagem por erro.

### Formato dos valores

| Tipo | Formato | Exemplos |
|---|---|---|
| `string` | Texto. Valor vazio só é aceito onde a variável é opcional. | `COM3`, `/dev/ttyACM0`, `pcma,pcmu` |
| `int` | Número inteiro, em decimal, pode ser negativo. | `115200`, `-1`, `8100` |
| `float64` | Número decimal. Usa ponto (`.`) como separador. | `0.3`, `4000`, `0.0002` |
| `bool` | Booleano. Aceita `true`/`false`, `1`/`0`, `t`/`f`, `T`/`F`, `TRUE`/`FALSE`, `True`/`False`. | `true`, `0` |
| `duration` (duração) | Número seguido de unidade: `ns`, `us`, `µs`, `ms`, `s`, `m`, `h`. Formas compostas como `1m30s` são aceitas. Número sem unidade é inválido, exceto `0`. | `200ms`, `5s`, `5m`, `1h30m`, `0s` |
| lista | `string` com valores separados por vírgula (`,`) ou barra vertical (`\|`), conforme indicado em cada variável. | `pcma,pcmu` |

Variáveis `string` com valores fixos (por exemplo `LOG_LEVEL`) não diferenciam maiúsculas de minúsculas.

### Variáveis obrigatórias

| Variável | Tipo | Padrão | Valores aceitos | Para quê |
|---|---|---|---|---|
| `MODEM_PORTNAME` | `string` | nenhum (obrigatória) | Nome da porta serial: `COM3` no Windows, `/dev/ttyACM0` no Linux. | Porta serial onde o modem está ligado. Não pode ser vazia. |
| `SIP_SERVER` | `string` | nenhum (obrigatória com `SIP_ENABLED=true`) | `host` ou `host:porta`, como `asterisk.local` ou `192.168.0.10:5060`. | Endereço do servidor Asterisk. Sem porta, usa a porta SIP padrão. |
| `SIP_USERNAME` | `string` | nenhum (obrigatória com `SIP_ENABLED=true`) | Nome do ramal, como `1001`. | Ramal (conta SIP) em que o programa se registra no Asterisk. |

### Logs

| Variável | Tipo | Padrão | Valores aceitos | Para quê |
|---|---|---|---|---|
| `LOG_LEVEL` | `string` | `info` | `debug`, `info`, `warn`, `error` | Nível mínimo de log. `debug` também ativa o rastreio das mensagens SIP, o tráfego de bytes do modem e as estatísticas de RTP. |
| `LOG_FORMAT` | `string` | `console` | `console` (texto legível), `json` (um objeto JSON por linha) | Formato da saída de log. Os logs saem no erro padrão. |

### API HTTP

| Variável | Tipo | Padrão | Valores aceitos | Para quê |
|---|---|---|---|---|
| `HTTP_ENABLED` | `bool` | `true` | `true`, `false` | Liga a API HTTP de comandos AT brutos (`POST /at`). Com `false`, a API não sobe. |
| `HTTP_HOST` | `string` | `127.0.0.1` | Endereço IP ou nome de host. `127.0.0.1` aceita só conexões locais; `0.0.0.0` aceita conexões da rede. | Endereço em que a API escuta. Um aviso é registrado se a API estiver acessível pela rede sem `HTTP_TOKEN`. |
| `HTTP_PORT` | `int` | `8100` | `1` a `65535` | Porta TCP em que a API escuta. |
| `HTTP_TOKEN` | `string` | vazia (sem autenticação) | Qualquer texto | Se preenchido, cada pedido deve enviar `Authorization: Bearer <token>`. Oculto nos logs. |

### Porta serial

| Variável | Tipo | Padrão | Valores aceitos | Para quê |
|---|---|---|---|---|
| `MODEM_BAUDRATE` | `int` | `115200` | `300` a `4000000` | Velocidade da porta serial, em bits por segundo. Deve coincidir com a do modem. |
| `MODEM_DATABITS` | `int` | `8` | `5` a `8` | Número de bits de dados por quadro serial. |
| `MODEM_PARITY` | `int` | `0` | `0` nenhuma, `1` ímpar, `2` par, `3` mark, `4` space | Bit de paridade da serial. |
| `MODEM_STOPBITS` | `int` | `0` | `0` um bit de parada, `1` um e meio, `2` dois bits de parada | Número de bits de parada. |
| `MODEM_EVENTS_BUFFER_SIZE` | `int` | `4096` | `1` a `1048576` (número de eventos) | Tamanho da fila de eventos recebidos do modem. |
| `MODEM_READ_BUFFER_SIZE` | `int` | `256` | `16` a `65536` (bytes) | Tamanho de cada leitura da porta serial. |
| `MODEM_READ_TIMEOUT` | `duration` | `200ms` | `10ms` a `10s` | Tempo que uma leitura da serial espera antes de devolver o que já chegou. |
| `MODEM_COMMAND_TIMEOUT` | `duration` | `5s` | `100ms` a `5m` | Tempo máximo para a resposta de um comando AT. Ao estourar, a API devolve `504`. |
| `MODEM_CALL_TIMEOUT` | `duration` | `60s` | `1s` a `10m` | Tempo máximo para a resposta de `ATD` (discar) e `ATA` (atender). |

### Preparação do modem

Comandos enviados ao modem ao iniciar, nesta ordem: `ATZ` (reset, se `MODEM_RESET=true`), `ATE0` (eco desligado), comandos de preparação da linha (para `fxo`: `AT+GCI`, `AT+FCLASS=8`, `AT+VCID`, `AT+VSD`, `AT+VTD`, `AT+VGR`, `AT+VGT` e `AT+VSM`, cada um quando habilitado na tabela abaixo), `ATS0` (atendimento automático) e depois `MODEM_INIT_COMMANDS`.

Em `fxo`, os ajustes de voz (`AT+VSD`, `AT+VTD`, `AT+VGR`, `AT+VGT` e `AT+VSM`) são enviados de novo antes de cada chamada tomar a linha. Se o modem recusar um deles nesse momento, o erro vai para o log e a chamada continua.

| Variável | Tipo | Padrão | Valores aceitos | Para quê |
|---|---|---|---|---|
| `MODEM_LINE_TYPE` | `string` | `fxo` | `fxo` (linha fixa analógica), `gsm` (módulo GSM com chip SIM) | Tipo de linha. `fxo` envia `AT+FCLASS=8` (modo voz). `gsm` só prepara o modem; as chamadas não têm áudio nem são conectadas. |
| `MODEM_RESET` | `bool` | `true` | `true`, `false` | Envia `ATZ` antes da preparação. Atenção: o `ATZ` também religa o eco, por isso o eco é desligado depois do reset. |
| `MODEM_CALLER_ID` | `bool` | `true` | `true`, `false` | Liga o identificador de chamadas: `AT+VCID=1` em `fxo`, `AT+CLIP=1` em `gsm`. |
| `MODEM_AUTO_ANSWER_RINGS` | `int` | `0` | `-1` a `255` (toques) | Número de toques antes de o modem atender sozinho (`ATS0`). `0` envia `ATS0=0` (atendimento automático desligado, o modo normal deste programa). `-1` não envia o comando e mantém a configuração própria do modem. |
| `MODEM_VOICE_CODEC` | `int` | `1` | `-1` a `255` | Codec do modo voz (`AT+VSM=codec,taxa,0,0`, sem compressão de silêncio). No CX93010, `1` é PCM de 8 bits sem sinal. `-1` não envia o comando e mantém o codec atual do modem. |
| `MODEM_VOICE_SAMPLE_RATE` | `int` | `8000` | somente `8000` | Taxa de amostragem do modo voz, em Hz. O programa só suporta 8000 Hz. |
| `MODEM_PIN` | `string` | vazia | 4 dígitos, normalmente | PIN do chip SIM. Usado só com `MODEM_LINE_TYPE=gsm`, e apenas se o SIM pedir (PIN errado pode bloquear o chip). Oculto nos logs. |
| `MODEM_INIT_COMMANDS` | `string` | vazia | Comandos AT separados por `\|`, como `AT+VRN=0\|AT+VRX=...` | Comandos AT extras enviados depois da preparação, em ordem. Itens vazios são ignorados. Oculto nos logs, pois podem conter dados sensíveis. |
| `MODEM_RECONNECT_DELAY` | `duration` | `5s` | `100ms` a `10m` | Tempo de espera antes de reabrir a porta serial após uma falha. Enquanto a porta está fechada, a API devolve `503`. |
| `MODEM_COUNTRY_CODE` | `string` | `AE` | dois dígitos hexadecimais, ou vazio | País enviado com `AT+GCI`, antes do modo voz. Vazio não envia o comando. |
| `MODEM_SILENCE_ENABLED` | `bool` | `false` | `true`, `false` | Declara a intenção de usar o `AT+VSD`. `false` nunca o envia, independentemente dos outros `MODEM_SILENCE_*`. |
| `MODEM_SILENCE_MODE` | `int` | `128` | `-1` a `255` | Sensibilidade (`sds`) do `AT+VSD=sds,sdi`: ruído da linha tratado como silêncio. `-1` não envia o comando. |
| `MODEM_SILENCE_DETECTION` | `bool` | `false` | `true`, `false` | `false` envia `sdi=0`, desligando a detecção de silêncio longo do modem. `true` envia `MODEM_SILENCE_INTERVAL`. Junto com `MODEM_SILENCE_ENABLED=true`, é necessária para `CALL_SILENCE_HANGUP` funcionar. |
| `MODEM_SILENCE_INTERVAL` | `int` | `50` | `0` a `255` | Intervalo de silêncio (`sdi`) em décimos de segundo (`50` = 5,0 s), usado quando `MODEM_SILENCE_DETECTION=true`. |
| `MODEM_VOICE_RX_GAIN` | `int` | `128` | `-1` a `255` | Ganho do áudio vindo da linha, `AT+VGR`. `-1` não envia o comando. Confira a escala no manual do modem. |
| `MODEM_VOICE_TX_GAIN` | `int` | `128` | `-1` a `255` | Ganho do áudio enviado à linha, `AT+VGT`. `-1` não envia o comando. |
| `MODEM_VOICE_DTMF_DURATION` | `int` | `30` | `-1` a `255` | Duração dos tons DTMF que o modem detecta, `AT+VTD`. `-1` não envia o comando. |

### Controle da chamada

| Variável | Tipo | Padrão | Valores aceitos | Para quê |
|---|---|---|---|---|
| `CALL_EXTENSION` | `string` | `s` | Qualquer nome não vazio, como `1001` ou `s`. | Ramal do Asterisk que recebe as chamadas vindas da linha. É o destino do INVITE enviado quando a linha toca. |
| `CALL_CALLERID_WAIT` | `duration` | `4s` | `0s` a `30s` | Tempo de espera pelo identificador de chamada depois do toque, antes de discar para o Asterisk. `0s` não espera. |
| `CALL_RING_TIMEOUT` | `duration` | `7s` | `2s` a `1m` | Se nenhum `RING` chegar nesse tempo, considera-se que quem ligou desistiu e a chamada é encerrada. |
| `CALL_DIAL_DELAY` | `duration` | `0s` | `0s` a `30s` | Depois de discar o número, espera esse tempo antes de configurar a voz e tomar a linha. `0s` toma a linha logo. |
| `CALL_DUPLEX` | `string` | `full` | `full` (ouve e fala ao mesmo tempo, usa `AT+VTR`), `half` (alterna, usa `AT+VRX` e `AT+VTX`) | Use `half` se o modem não suportar os dois sentidos. No modo half, o cancelamento de eco fica desativado. |
| `CALL_HALF_THRESHOLD` | `float64` | `500` | `1` a `32767` (RMS) | Só no modo half. Nível de volume acima do qual o programa passa a transmitir para a linha em vez de ouvir. |
| `CALL_HALF_HANG` | `duration` | `600ms` | `100ms` a `10s` | Só no modo half. Tempo de silêncio após o qual o programa volta a ouvir. |
| `CALL_SILENCE_HANGUP` | `bool` | `false` | `true`, `false` | Desliga quando o modem avisa silêncio prolongado (códigos `<DLE>` de silêncio). |
| `CALL_BUSY_HANGUP` | `bool` | `true` | `true`, `false` | Desliga quando o modem avisa linha ocupada (`<DLE>b`). `false` ignora esses avisos; a chamada então termina só pelo outro lado ou pela SIP. |
| `CALL_BUSY_CONFIRMS` | `int` | `2` | `1` a `10` | Quantos avisos de ocupado dentro de `CALL_BUSY_WINDOW` desligam a chamada. `1` desliga já no primeiro. Cada aviso é registrado no log, para distinguir um falso. |
| `CALL_BUSY_WINDOW` | `duration` | `3s` | `500ms` a `1m` | Janela em que os avisos de ocupado são contados. Avisos mais antigos são esquecidos. |
| `CALL_EARLY_MEDIA` | `bool` | `false` | `true`, `false` | Atende a linha quando o Asterisk envia `183` (mídia antecipada), antes de a chamada ser atendida. A ligação pode começar a ser cobrada antes. |
| `CALL_TRANSFER_ENABLED` | `bool` | `false` | `true`, `false` | Aceita `REFER` (transferência). A transferência é feita como flash de gancho seguido do número discado na linha. Útil atrás de um PABX. |
| `CALL_DTMF_LEVEL` | `float64` | `6000` | `100` a `16000` | Amplitude de cada tom DTMF enviado para a linha (teclas pressionadas do lado do Asterisk). |
| `CALL_RECORD_ENABLE` | `bool` | `false` | `true`, `false` | Grava cada chamada em um arquivo WAV chamado `AAAAMMDD-HHMMSS_origem_to_destino.wav`. |
| `CALL_RECORD_PATH` | `string` | `recordings` | qualquer diretório | Onde as gravações são salvas. O diretório é criado quando necessário. |
| `CALL_RECORD_STEREO` | `bool` | `true` | `true`, `false` | `true`: a linha no canal esquerdo e o Asterisk no direito. `false`: os dois são misturados em um canal. |
| `CALL_TONE_REFERENCE_HZ` | `float64` | `425` | `200` a `1000` | Frequência do A4 (nota MIDI 69), referência dos tons. O padrão, 425 Hz, é o usado no Brasil. |
| `CALL_TONE_BPM` | `float64` | `60` | `20` a `300` | Andamento dos tons, em batidas por minuto. A 60 BPM, uma batida dura um segundo. |
| `CALL_TONE_LEVEL` | `float64` | `8000` | `100` a `16000` | Amplitude de pico dos tons. |
| `CALL_DIAL_TONE_ON_BEATS` | `float64` | `2` | `0.0625` a `16` | Tom de discagem: batidas com som em cada ciclo. |
| `CALL_DIAL_TONE_OFF_BEATS` | `float64` | `0` | `0` a `16` | Tom de discagem: batidas de silêncio em cada ciclo. `0` deixa o tom de discagem contínuo. |
| `CALL_BUSY_TONE_ON_BEATS` | `float64` | `0.25` | `0.0625` a `16` | Tom de ocupado: batidas com som em cada ciclo. A 60 BPM, `0.25` são 250 ms. |
| `CALL_BUSY_TONE_OFF_BEATS` | `float64` | `0.25` | `0` a `16` | Tom de ocupado: batidas de silêncio em cada ciclo. A 60 BPM, `0.25` são 250 ms. |
| `CALL_BUSY_TONE_DURATION` | `duration` | `4s` | `0s` a `1m` | Por quanto tempo o tom de ocupado toca antes de a chamada terminar. |
| `CALL_IVR_EXTENSION` | `string` | vazio | qualquer número | Número do Asterisk que inicia a URA: as chamadas para ele tocam o tom de discagem, coletam dígitos até o terminador e discam na linha. Vazio desliga a URA. |
| `CALL_IVR_MIN_NUMBER` | `int` | `0` | `0` a `2147483647` | Menor número que a URA aceita. |
| `CALL_IVR_MAX_NUMBER` | `int` | `300` | até `2147483647` | Maior número que a URA aceita. Números fora da faixa ouvem o tom de ocupado. |
| `CALL_IVR_MAX_DIGITS` | `int` | `11` | `1` a `20` | Máximo de dígitos que a URA coleta. |
| `CALL_IVR_TERMINATOR` | `string` | `#` | `#` ou `*` | Tecla que encerra os dígitos. Ela não é discada. |
| `CALL_IVR_TIMEOUT` | `duration` | `10s` | `1s` a `2m` | Espera máxima por cada tecla. |
| `CALL_LINE_DIAL_ENABLED` | `bool` | `false` | `true`, `false` | Quem liga pela linha ouve o tom de discagem e disca um ramal do Asterisk. Exige `CALL_DUPLEX=full`. |
| `CALL_LINE_DIAL_PREFIX` | `string` | `1` | somente dígitos, ou vazio | Dígitos com que o ramal começa. |
| `CALL_LINE_DIAL_DIGITS` | `int` | `4` | tamanho do prefixo + 1 a `20` | Quantidade de dígitos que quem liga discará. |
| `CALL_LINE_DIAL_TIMEOUT` | `duration` | `10s` | `1s` a `2m` | Espera máxima por cada tecla. |
| `CALL_ANSWER_AFTER_RINGS` | `int` | `0` | `0` a `20` | Toques antes de chamar o Asterisk, para que outros telefones da linha atendam antes. `0` ou `1` chamam logo. Se a linha parar de tocar antes, a chamada é descartada. |
| `CALL_MAX_DURATION` | `duration` | `180s` | `0s` (sem limite) a `24h` | Encerra uma chamada atendida depois desse tempo. |
| `CALL_UNDERRUN_REPEATS` | `int` | `2` | `0` a `10` | Quando o modem fica sem áudio para enviar (`<DLE>u`), o último bloco é reenviado essas vezes. `0` desliga. |

### SIP

| Variável | Tipo | Padrão | Valores aceitos | Para quê |
|---|---|---|---|---|
| `SIP_ENABLED` | `bool` | `true` | `true`, `false` | Liga a linha ao Asterisk. Com `false`, o SIP não é iniciado, as outras variáveis `SIP_*` não são necessárias e um toque só é registrado no log: o programa não mexe na linha, que pode ser controlada pela API HTTP. |
| `SIP_TRANSPORT` | `string` | `udp` | `udp`, `tcp`, `tls` (sem diferenciar maiúsculas) | Protocolo de transporte da sinalização SIP. |
| `SIP_PASSWORD` | `string` | vazia | Qualquer texto | Senha do ramal, usada na autenticação digest. Oculta nos logs. |
| `SIP_USER_AGENT` | `string` | vazia (usa `SIP_USERNAME`) | Qualquer texto | Valor do cabeçalho `User-Agent` nas mensagens SIP. |
| `SIP_LOCAL_IP` | `string` | vazia (detectado) | Endereço IP desta máquina | Endereço local anunciado no SIP e no RTP. Vazio usa o endereço da rota até o servidor. Preencha se a máquina tiver mais de uma interface de rede. |
| `SIP_LOCAL_PORT` | `int` | `0` | `0` a `65535` | Porta SIP local. `0` escolhe uma porta livre. |
| `SIP_RTP_PORT_MIN` | `int` | `0` | `0` a `65535` | Menor porta para o áudio (RTP). Use junto com `SIP_RTP_PORT_MAX` para abrir uma faixa no firewall. `0` nas duas escolhe qualquer porta. |
| `SIP_RTP_PORT_MAX` | `int` | `0` | `0` a `65535`, não menor que `SIP_RTP_PORT_MIN` | Maior porta para o áudio (RTP). |
| `SIP_REGISTER` | `bool` | `true` | `true`, `false` | Registra o ramal no servidor. Com `false`, o programa só recebe chamadas enviadas diretamente a ele, sem registro. |
| `SIP_REGISTER_EXPIRY` | `duration` | `5m` | `10s` a `24h` | Validade do registro pedida ao Asterisk. O programa renova antes de expirar. |
| `SIP_REGISTER_RETRY` | `duration` | `15s` | `1s` a `1h` | Tempo de espera antes de tentar registrar de novo após uma falha. |
| `SIP_START_TIMEOUT` | `duration` | `30s` | `1s` a `10m` | Tempo máximo para o cliente SIP subir (incluindo o registro) antes de o programa parar. |
| `SIP_REQUEST_TIMEOUT` | `duration` | `10s` | `1s` a `5m` | Tempo de espera pela resposta a um pedido SIP (INVITE, REGISTER, BYE etc.). |
| `SIP_RING_TIMEOUT` | `duration` | `90s` | `1s` a `10m` | Tempo de espera para a chamada ser atendida pela linha, quando o Asterisk liga para o ramal. |
| `SIP_INCOMING_BUFFER_SIZE` | `int` | `4` | `1` a `1024` (número de mensagens) | Quantas mensagens SIP recebidas podem esperar para ser processadas. |
| `SIP_CODECS` | lista de `string` | `pcma,pcmu` | `pcma` (G.711 A-law), `pcmu` (G.711 μ-law), separados por vírgula | Codecs de áudio oferecidos e aceitos, em ordem de preferência. Vazio usa os dois. |
| `SIP_JITTER_BUFFER` | `duration` | `100ms` | `20ms` a `2s` | Buffer que absorve variações no tempo de chegada dos pacotes RTP. Valores maiores somam atraso e reduzem falhas. |
| `SIP_SEND_AHEAD` | `duration` | `60ms` | `0s` a `1s` | Quanto áudio é enviado adiantado em relação ao relógio, para cobrir variações de tempo. |
| `SIP_DTMF_DURATION` | `duration` | `120ms` | `40ms` a `8s` | Duração de cada tom DTMF enviado ao Asterisk (RFC 2833) ou à linha. |
| `SIP_DTMF_VOLUME` | `int` | `10` | `1` a `63` (dBm0) | Volume dos tons DTMF, em dBm0 negativos (`10` significa -10 dBm0). |
| `SIP_DTMF_PAYLOAD` | `int` | `101` | `96` a `127` | Tipo de payload RTP usado para os eventos DTMF (RFC 2833). Deve coincidir com a configuração do Asterisk. |
| `SIP_DTMF_BUFFER_SIZE` | `int` | `32` | `1` a `1024` (número de eventos) | Tamanho da fila de teclas DTMF aguardando envio. |
| `SIP_TLS_CA` | `string` | vazia (raízes do sistema) | Caminho para um arquivo PEM | Autoridade certificadora usada para verificar o servidor em TLS. Vazio usa os certificados do sistema operacional. |
| `SIP_TLS_CERT` | `string` | vazia | Caminho para um arquivo PEM | Certificado de cliente para TLS. Deve ser definido junto com `SIP_TLS_KEY`. Opcional. |
| `SIP_TLS_KEY` | `string` | vazia | Caminho para um arquivo PEM | Chave privada do `SIP_TLS_CERT`. Deve ser definida junto com `SIP_TLS_CERT`. |
| `SIP_TLS_SERVER_NAME` | `string` | vazia | Nome de host | Nome esperado no certificado do servidor. Útil quando `SIP_SERVER` é um endereço IP. |
| `SIP_TLS_INSECURE` | `bool` | `false` | `true`, `false` | Não verifica o certificado do servidor. Só para testes. |
| `SIP_SRTP` | `bool` | `false` | `true`, `false` | Cifra o áudio (SRTP, com troca de chave SDES). Use junto com `SIP_TRANSPORT=tls`, pois as chaves trafegam na mensagem SIP. |
| `SIP_RTP_SYMMETRIC` | `bool` | `false` | `true`, `false` | Aceita áudio de qualquer endereço de origem e responde a ele. Use quando o Asterisk está atrás de NAT. |

### Áudio

| Variável | Tipo | Padrão | Valores aceitos | Para quê |
|---|---|---|---|---|
| `AUDIO_FORMAT` | `string` | `pcmu8` | `pcmu8` (PCM de 8 bits sem sinal, silêncio em 128), `pcms8` (PCM de 8 bits com sinal, silêncio em 0), `pcm16` (PCM de 16 bits com sinal) | Formato do áudio trocado com o modem, nos dois sentidos. A ponte converte para 16 bits antes do processamento. Use `pcms8` se o áudio da linha ficar em 0 e 255 em vez de perto de 128. |
| `AUDIO_FRAME_DURATION` | `duration` | `20ms` | `5ms` a `200ms` | Duração de cada quadro de áudio processado pelos filtros. |
| `AUDIO_HIGHPASS_CUTOFF` | `float64` | `200` | `1` a `3999` (Hz) | Frequência de corte do filtro passa-altas, que remove zumbido e ruído de baixa frequência. |

### Cancelamento de eco

| Variável | Tipo | Padrão | Valores aceitos | Para quê |
|---|---|---|---|---|
| `ECHO_ENABLED` | `bool` | `true` | `true`, `false` | Liga o cancelador de eco. Desligado automaticamente no modo half. |
| `ECHO_DELAY` | `duration` | `0s` | `0s` a `2s` | Estimativa inicial do tempo entre enviar áudio para a linha e ouvir o eco, gasto nos buffers da serial e do modem. Subestimar é mais seguro. |
| `ECHO_TAIL` | `duration` | `64ms` | `1ms` a `500ms` | Comprimento do caminho do eco que o cancelador modela, contado a partir do atraso. |
| `ECHO_STEP` | `float64` | `0.3` | `0.001` a `1.999` (sem incluir `2`) | Velocidade de adaptação do cancelador. Valores maiores adaptam mais rápido, mas são menos estáveis. |
| `ECHO_BACKLOG` | `duration` | `1s` | `20ms` a `10s` | Quanto áudio de referência é guardado enquanto nada é recebido da linha. |
| `ECHO_AUTO_DELAY` | `bool` | `true` | `true`, `false` | Mede o atraso do eco durante a chamada, até `ECHO_MAX_DELAY`. `ECHO_DELAY` vira o ponto de partida. |
| `ECHO_MAX_DELAY` | `duration` | `500ms` | `0s` a `2s` | Maior atraso que a medição automática pode encontrar. |
| `ECHO_SUPPRESS` | `bool` | `true` | `true`, `false` | Silencia o eco que sobra quando só o outro lado é ouvido, e preenche o silêncio com ruído de conforto parecido com o da linha. |

### Redução de ruído

| Variável | Tipo | Padrão | Valores aceitos | Para quê |
|---|---|---|---|---|
| `NOISE_ENABLED` | `bool` | `true` | `true`, `false` | Liga a redução de ruído. |
| `NOISE_GAIN_FLOOR` | `float64` | `0.15` | `0.001` a `1` | Maior atenuação aplicada a uma frequência, como fator (`0.15` equivale a cerca de -16 dB). Valores menores tiram mais ruído, mas podem soar artificiais. |
| `NOISE_BIAS` | `float64` | `3` | `0.1` a `100` | Correção da estimativa do piso de ruído, que tende a subestimar o ruído médio. |
| `NOISE_WINDOW` | `duration` | `1500ms` | `100ms` a `30s` | Até quanto atrás se procura o nível mais baixo. Precisa ser longa o bastante para incluir uma pausa na fala. |
| `NOISE_KEEP_TONES` | `bool` | `true` | `true`, `false` | Não atenua tons (chamando, ocupado, música de espera), para que não sejam confundidos com ruído. |

### Controle automático de ganho

| Variável | Tipo | Padrão | Valores aceitos | Para quê |
|---|---|---|---|---|
| `GAIN_ENABLED` | `bool` | `true` | `true`, `false` | Liga o controle automático de ganho. |
| `GAIN_TARGET` | `float64` | `4000` | `1` a `32767` (RMS) | Nível-alvo do áudio, em RMS. `4000` equivale a cerca de -18 dBFS. |
| `GAIN_GATE` | `float64` | `200` | `1` a `32767` (RMS) | Nível abaixo do qual o áudio é considerado silêncio e o ganho não sobe. `200` equivale a cerca de -44 dBFS. |
| `GAIN_MIN` | `float64` | `0.25` | `0.01` a `100` | Menor ganho que pode ser aplicado. |
| `GAIN_MAX` | `float64` | `4` | `GAIN_MIN` a `100` | Maior ganho que pode ser aplicado. |
| `GAIN_ATTACK` | `float64` | `0.005` | `0.000001` a `1` | Velocidade de redução do ganho quando o áudio está alto. Valores maiores reagem mais rápido. |
| `GAIN_RELEASE` | `float64` | `0.0002` | `0.000001` a `1` | Velocidade de aumento do ganho quando o áudio está baixo. Valores menores são mais suaves. |
| `GAIN_KNEE` | `float64` | `24000` | `1` a `32766` | Nível acima do qual os picos são comprimidos, para evitar distorção. |

## API HTTP de comandos AT

`POST /at`, com um comando no corpo. A resposta é o que o modem enviou, com eco e quebras de linha.

```bash
curl -X POST http://127.0.0.1:8100/at --data 'ATI'
curl -X POST http://127.0.0.1:8100/at -H "Authorization: Bearer $HTTP_TOKEN" --data 'AT+VSM=?'
```

No PowerShell, use `curl.exe` no lugar de `curl`.

| Status | Significado |
|---|---|
| 200 | Resposta do modem (inclusive `ERROR`). |
| 400 | Corpo vazio, mais de um comando ou comando de dados de voz (`+VRX`, `+VTX`, `+VTR`). |
| 401 | Token ausente ou errado. |
| 403 | Pedido vindo de um navegador (cabeçalho `Origin`). |
| 409 | Há uma chamada usando o modem e o pedido foi cancelado ou expirou enquanto esperava. |
| 503 | Modem desconectado. |
| 504 | O modem não respondeu a tempo; o corpo traz o que chegou. |

**Durante uma chamada** (do primeiro toque, ou da chamada SIP, até a linha ser liberada), o pedido fica bloqueado: o comando só é enviado depois que a chamada termina. Se o cliente desistir antes (por exemplo `curl --max-time 10`), nada é enviado. Com `CALL_MAX_DURATION=0s`, a espera não tem limite.

**Atenção:** quem alcança a API pode fazer ligações pela sua linha. Por isso ela só escuta em `127.0.0.1`. Para abrir na rede, defina `HTTP_HOST=0.0.0.0` e um `HTTP_TOKEN`; não há HTTPS, então use rede local ou VPN.

Comandos como `ATZ`, `AT&F` ou `AT+FCLASS=0` desfazem a preparação do modem. Em `fxo`, o modo voz (`AT+FCLASS=8`) é configurado de novo antes da próxima chamada, mas as outras configurações (identificador de chamadas, codec, ganhos etc.) não: reinicie o programa depois desses comandos.

## Logs

Os logs usam [zap](https://github.com/uber-go/zap) e saem no erro padrão, em texto ou JSON (`LOG_FORMAT`). No nível `info`, todo evento do modem é registrado (o `RING` também tem mensagem própria), assim como os eventos de voz (códigos `<DLE>`), as teclas pressionadas, as chamadas SIP e quanto tempo cada discagem na linha levou (`line dial returned`). Com `LOG_LEVEL=debug`, aparecem também:

- cada byte enviado e recebido do modem em modo de comando, cada linha interpretada e o tempo de cada resposta;
- códigos `<DLE>` e estatísticas do fluxo de voz, incluindo o nível mínimo, máximo e médio do áudio vindo da linha (`rx_min`, `rx_max`, `rx_mean`);
- linhas `audio level` a cada 5 segundos, com o RMS e o pico de cada sentido antes e depois dos seus filtros (`line_raw`, `line_filtered`, `remote_raw`, `remote_filtered`);
- mensagens SIP completas e estatísticas de RTP;
- `RING line received` (info) para cada toque que o modem avisa, com a indicação de haver comando aguardando e de modo voz ligado; `event loop started`, `event loop alive` (debug, a cada 30 s) e `event loop stopped`, para distinguir linha muda de um loop parado;
- `voice mode entered` e `modem back to command mode` (info), as mudanças de estado que decidem se o texto do modem é lido;
- `line text arrived during voice mode and was not read as an event` (warn) quando `RING`, `NO CARRIER` ou `BUSY` chega com o modem em modo voz, onde o texto é lido como áudio.
- estimativas do atraso de eco, pedidos HTTP e a configuração carregada.

O áudio não é registrado byte a byte. Senha SIP, token, resposta de autenticação e chaves SRTP são ocultados. Os logs do modem mostram os dados de todos os comandos como são, inclusive os de `ATD`, `ATA`, `AT+CPIN` e `AT+CMGS` (o número discado, o PIN e as respostas a eles), então use `LOG_LEVEL=debug` só onde esses valores podem ser vistos. Números de telefone e nomes de quem ligou também aparecem nos logs do `bridge` e do SIP, como o destino de cada chamada.

## Desativar SIP ou HTTP

| `SIP_ENABLED` | `HTTP_ENABLED` | O que roda |
|---|---|---|
| `true` | `true` | Gateway e API (padrão). |
| `true` | `false` | Só o gateway. |
| `false` | `true` | Preparação do modem e API, sem Asterisk. |
| `false` | `false` | Só a preparação do modem; os eventos vão para o log. |

## Como funciona

```
linha ── modem ──serial── [modem] ── [filter] ── [sip] ──SIP/RTP── Asterisk
                             │           │         │
                             └────── [bridge] ─────┘
                                        │
                             [api] POST /at
```

`main` apenas liga os pacotes: lê a configuração, cria cada objeto e inicia o modem, o cliente SIP e a API.

| Pacote | O que é | Responsabilidades |
|---|---|---|
| `main` | Ponto de entrada (`main.go`). | Cria o logger, o modem, o cliente SIP, os filtros, a ponte e a API a partir da configuração. Reconecta o modem quando a porta serial é perdida. |
| `config` | Configuração. | Declara cada parâmetro, lê do ambiente e do `.env` e confere cada valor na faixa aceita antes de iniciar. |
| `modem` | Conexão com o modem. | Abre a porta serial e envia os comandos AT um por vez, associando cada resposta ao seu comando. Publica as linhas não solicitadas, como `RING`, como eventos. Entra e sai do modo voz e decodifica os códigos `<DLE>`. |
| `at` | Conjunto de comandos AT. | Define os comandos que o programa envia ao modem: genéricos (reset, discar, atender, desligar), linha fixa (modo voz e suas configurações) e GSM (PIN, sinal, registro, operadora). Eles passam pelo pacote `modem`. |
| `sip` | Ponto SIP. | Registra o ramal no Asterisk e o renova. Faz e recebe chamadas. Transporta o áudio G.711 por RTP (ou SRTP) e envia e recebe DTMF (RFC 2833 ou SIP INFO). |
| `filter` | Processamento de áudio. | Limpa o áudio de cada chamada nos dois sentidos: passa-altas, cancelamento de eco, redução de ruído e controle automático de ganho. Também estima o atraso do eco e detecta fala. |
| `tone` | Tons de chamada. | Sintetiza os tons de discagem e de ocupado a partir de notas (número MIDI, andamento em batidas), de modo que frequência e cadência vêm da configuração. |
| `bridge` | Controle da chamada. | Liga a linha ao Asterisk. Decide o que fazer com cada toque ou chamada, toca os tons, coleta os dígitos da URA e da discagem pela linha, converte o áudio entre o modem e o SIP, alterna entre ouvir e falar no modo half, faz transferências e grava as chamadas. |
| `api` | HTTP. | Atende `POST /at`: envia o comando ao modem e devolve a resposta. Confere o token de autenticação e recusa pedidos vindos de navegadores. |

Só há uma chamada por vez: uma segunda chamada do Asterisk recebe `486`. Se a porta serial falhar, o programa tenta reabri-la e responde `503` enquanto isso.

### Áudio

O modem trabalha em PCM de 8 bits sem sinal a 8 kHz (`AT+VSM=1,8000,0,0`), que o programa converte para 16 bits. Por padrão usa `AT+VTR` (os dois sentidos juntos). O `AT+VTR` do CX930xx não cancela eco; isso é feito pelo programa. Com `CALL_DUPLEX=half`, ele alterna entre ouvir e falar conforme o volume vindo do Asterisk, sem permitir interrupção.

As teclas da linha chegam como códigos `<DLE>` e seguem por RTP (ou SIP INFO). As teclas do Asterisk são geradas como tons dentro do áudio, para não interromper o fluxo de voz.

### Fluxos de chamada

- **Linha → Asterisk:** quando a linha toca, o programa espera `CALL_ANSWER_AFTER_RINGS` toques, se definido, para que outros telefones da linha atendam antes. Depois liga para `CALL_EXTENSION`. Com `CALL_LINE_DIAL_ENABLED=true`, ele atende a linha, toca o tom de discagem e coleta `CALL_LINE_DIAL_DIGITS` dígitos que começam com `CALL_LINE_DIAL_PREFIX`; esse ramal é então chamado. Ramal inválido recebe o tom de ocupado.
- **Asterisk → linha:** uma chamada para `CALL_IVR_EXTENSION` é atendida pelo programa, que toca o tom de discagem, coleta dígitos até `CALL_IVR_TERMINATOR` e os disca na linha quando estão na faixa. As demais chamadas são discadas diretamente na linha. Nos dois casos, o número é discado em modo de comando (`ATD<número>;`, como no projeto pstnxsip); depois o programa espera `CALL_DIAL_DELAY` e toma a linha em modo voz. Se a linha estiver ocupada ou o número estiver fora da faixa, quem ligou ouve o tom de ocupado por `CALL_BUSY_TONE_DURATION`.
- **Tons:** os tons de discagem e de ocupado são sintetizados a partir de notas: A4 em `CALL_TONE_REFERENCE_HZ`, andamento `CALL_TONE_BPM` e durações em batidas. Com os padrões, os tons seguem a padronização brasileira: a discagem é contínua em 425 Hz, e o ocupado toca 250 ms ligado e 250 ms desligado, também em 425 Hz. Os tons de chamando (ringback) e de congestionamento (reorder) não são gerados.
- **Duração máxima:** uma chamada atendida termina depois de `CALL_MAX_DURATION`.
- **Gravação:** com `CALL_RECORD_ENABLE=true`, cada chamada é gravada em `CALL_RECORD_PATH` como `AAAAMMDD-HHMMSS_origem_to_destino.wav`, PCM de 16 bits a 8 kHz. Numa chamada vinda da linha, a origem é o número de quem ligou; numa chamada do Asterisk, é o identificador de chamada. O destino é o ramal ou o número discado. Os tons e os dígitos da URA não são gravados.
- **Underrun:** quando o modem avisa `<DLE>u` (sem áudio para enviar), o último bloco de áudio é reenviado `CALL_UNDERRUN_REPEATS` vezes.

## Limitações

- A linha analógica não avisa quando o outro lado atende: a chamada é dada como atendida logo após a discagem. Se o `ATD` demorar a voltar, ajuste os tempos de toque do modem (`MODEM_INIT_COMMANDS=AT+VRN=0`).
- O desligamento pela linha depende do que o modem detecta (tom de ocupado ou de discagem, interrupção de corrente e, opcionalmente, silêncio).
- Em GSM (`MODEM_LINE_TYPE=gsm`) só há a preparação do modem e comandos AT; as chamadas não têm áudio e não são conectadas.
- Só G.711. Não há codecs de banda larga.
- A discagem pela linha exige full duplex (`CALL_DUPLEX=full`). Enquanto o Asterisk toca o ramal, quem ligou ouve silêncio, pois ainda não há tom de chamada (ringback).
- `CALL_ANSWER_AFTER_RINGS` não percebe quando outro telefone atende. Ele só nota quando os toques param, dentro de `CALL_RING_TIMEOUT`.
- `CALL_SILENCE_HANGUP` só funciona com `MODEM_SILENCE_ENABLED=true` e `MODEM_SILENCE_DETECTION=true`.
- `CALL_BUSY_HANGUP` atua no aviso de ocupado da linha durante a chamada (`<DLE>b`), que pode ser um alarme falso. Com `CALL_BUSY_CONFIRMS=2`, a chamada termina só quando dois avisos chegam dentro de `CALL_BUSY_WINDOW`; um aviso isolado aparece no log como `busy report not confirmed yet`.

## Testes

```bash
go test ./...
```
