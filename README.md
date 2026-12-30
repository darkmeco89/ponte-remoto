# Ponte Remoto

[![Controlli](https://github.com/darkmeco89/ponte-remoto/actions/workflows/controlli.yml/badge.svg)](https://github.com/darkmeco89/ponte-remoto/actions/workflows/controlli.yml)

Controlla i tuoi PC Windows dai tuoi telefoni Android, da qualsiasi rete. Senza account, senza abbonamento e senza un server da gestire.

*Remote control for your own Windows PCs from Android. Direct WebRTC when possible, end-to-end encrypted, no account needed. Docs are in Italian.*

## Cosa fa

- Più monitor: uno, il successivo o tutti insieme
- Mouse, tocco diretto, tastiera, combinazioni di tasti, zoom; la vista segue il testo mentre scrivi
- File nei due sensi, appunti, audio
- Più PC dallo stesso telefono, fino a 5 dispositivi sullo stesso PC
- Accesso completo facoltativo: login, blocco schermo e finestre UAC

## Installazione

1. Scarica **[PonteRemoto.exe](https://github.com/darkmeco89/ponte-remoto/raw/main/scarica/PonteRemoto.exe)** e **[PonteRemoto.apk](https://github.com/darkmeco89/ponte-remoto/raw/main/scarica/PonteRemoto.apk)** solo da questa repo, poi [verificali](#verifica-quello-che-scarichi).
2. Apri `PonteRemoto.exe` sul PC (Windows 10/11 a 64 bit). Non ha una firma digitale a pagamento, quindi SmartScreen avvisa.
3. Installa `PonteRemoto.apk` sul telefono (Android 8 o successivo) e scrivi ID e password mostrati sul PC.

Le guide complete sono in [`tutorial/`](tutorial).

## Sicurezza

| | |
|---|---|
| Cifratura | Da un capo all'altro: ECDH P-256 effimero autenticato dalla password, poi AES-256-GCM, anche quando i dati passano dal tunnel |
| Password | Casuale, 12 caratteri (circa 59 bit), mai trasmessa; PBKDF2 con 600.000 iterazioni |
| Sul PC | Password protetta da DPAPI; riquadro sempre visibile durante una sessione; conferma facoltativa per ogni collegamento |
| Niente di nascosto | Nessuna installazione silenziosa, nessuna telemetria. Il servizio di sistema si installa solo dalla finestra, con conferma UAC, e si rimuove da lì |
| Componente esterno | `cloudflared` (Cloudflare) viene scaricato da GitHub e usato solo se l'impronta SHA-256 è quella scritta nel codice |

Limiti da conoscere: chi ha ID e password controlla il PC; i servizi pubblici usati per trovarsi vedono indirizzi IP e orari, non i contenuti;
il codice **non è stato esaminato da esperti indipendenti**. Dettagli e segnalazioni in [SECURITY.md](SECURITY.md).

Usalo solo su PC tuoi o con il permesso esplicito del proprietario.

## Verifica quello che scarichi

**Impronta.** Confronta il risultato con [`scarica/SHA256SUMS.txt`](scarica/SHA256SUMS.txt):

```powershell
Get-FileHash .\PonteRemoto.exe -Algorithm SHA256
```

**Provenienza.** L'exe allegato a una *release* è compilato da GitHub. Con la [CLI di GitHub](https://cli.github.com) puoi controllare da quale repo e commit viene:

```bash
gh attestation verify PonteRemoto.exe --repo darkmeco89/ponte-remoto
```

**Ricompilazione.** La compilazione è riproducibile: a parità di strumenti `host/compila.sh` produce lo stesso file, byte per byte. L'impronta compare anche nel registro di ogni controllo automatico (*Actions → Controlli*), che la confronta con il file pubblicato in `scarica/`.

**Firma dell'apk.** Il certificato deve avere questa impronta SHA-256:

```text
26ea843324adc295c99d6432c1497d4152df0f158e9041914ed91d3092a61448
```

**VirusTotal.** Quando è configurata, la scansione viene aggiunta alle note della release con il collegamento al risultato completo. I programmi di
controllo remoto senza firma a pagamento ricevono spesso falsi allarmi: guarda quali motori segnalano e che cosa. E zero segnalazioni non
dimostrano che un programma è sicuro: contano di più il codice aperto e la provenienza verificabile.

## Compilare

Da Linux (Ubuntu 24.04 o WSL), con Go alla versione scritta in `host/go.mod`:

```bash
sudo apt install g++-mingw-w64-x86-64-posix nasm make git
```

```bash
./host/compila.sh
```

L'apk si compila con `android/compila.sh`, impostando `ANDROID_SDK`. La prima volta crea una chiave di firma tua in `android/firma`: conservala e non pubblicarla.

## Com'è fatto

| Cartella | Contenuto |
|---|---|
| `host/` | Programma per il PC: Go per rete e logica, C++ per Windows |
| `android/` | App: interfaccia web in `assets`, contenitore in Java |
| `scarica/` | Exe e apk pronti, con le impronte |
| `tutorial/` | Guide in PDF e i loro sorgenti |

La [guida al codice](tutorial) spiega ogni file. Nome, grafica e codice sono originali; il progetto non è collegato ad altri prodotti di controllo remoto.

I componenti di terze parti e le loro licenze sono in [LICENZE-TERZE-PARTI.txt](LICENZE-TERZE-PARTI.txt).
