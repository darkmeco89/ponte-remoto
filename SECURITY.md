# Sicurezza

## Segnalare un problema

Non aprire una issue pubblica. Usa **Security → Report a vulnerability** in questa repo. Indica versione, passaggi per riprodurlo e conseguenze.
È un progetto personale: le risposte arrivano appena possibile, senza tempi garantiti. Riceve correzioni solo l'ultima versione.

## Da cosa protegge

- **Chi ascolta la rete o gestisce i servizi intermedi** (segnalazione, tunnel) vede indirizzi IP, orari e quantità di dati, non schermo, tasti o file.
- **Chi conosce solo l'ID** non può collegarsi né trovare il PC: anche il nome del canale dipende dalla password.
- **Tentativi sulla password:** è casuale, di circa 59 bit, e ogni tentativo costa 600.000 iterazioni di PBKDF2.
- **Altri utenti dello stesso PC:** con l'Accesso completo le impostazioni sono leggibili solo da SYSTEM e amministratori, e la finestra parla con il servizio attraverso una pipe riservata a chi l'ha installato.

## Da cosa non protegge

- **Chi ha ID e password** ha il pieno controllo del PC. Per revocare l'accesso crea una nuova password: scollegare il dispositivo non basta.
- **Un telefono o un PC già compromessi.** L'app conserva i codici nella propria memoria privata: usa il blocco schermo.
- **Indisponibilità** dei servizi pubblici gratuiti usati per collegarsi.

## Scelte da conoscere

- **UPnP:** per il collegamento diretto si apre una porta UDP sul router, chiusa a fine sessione. Si disattiva con `"upnp": false`.
- **Tunnel pronto:** un indirizzo casuale di Cloudflare resta attivo per collegarsi subito; senza password non risponde. Si disattiva con `"rapido": false`.
- **Accesso completo:** il motore gira come SYSTEM, necessario per login e UAC. È spento finché non lo attivi.
- **Ctrl+Alt+Canc:** l'Accesso completo imposta la regola `SoftwareSASGeneration`; la rimozione la riporta com'era.

## Controlli automatici

A ogni modifica: compilazione, `go vet`, `govulncheck` sulle vulnerabilità note, CodeQL (sulle repo pubbliche) e ricerca di chiavi pubblicate per errore.
Le azioni di GitHub sono fissate al commit esatto e hanno i permessi minimi.
