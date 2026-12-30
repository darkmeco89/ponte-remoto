# Scarica Ponte Remoto 1.4.0

| File | Per | |
|---|---|---|
| `PonteRemoto.exe` | PC con Windows 10/11 a 64 bit | [Scarica](https://github.com/darkmeco89/ponte-remoto/raw/main/scarica/PonteRemoto.exe) |
| `PonteRemoto.apk` | Telefono con Android 8 o successivo | [Scarica](https://github.com/darkmeco89/ponte-remoto/raw/main/scarica/PonteRemoto.apk) |

Le impronte sono in [`SHA256SUMS.txt`](SHA256SUMS.txt). Per controllare l'exe su Windows, in PowerShell:

```powershell
Get-FileHash .\PonteRemoto.exe -Algorithm SHA256
```

L'exe non ha una firma digitale a pagamento, quindi Windows può avvisare. A ogni modifica GitHub ricompila il codice e confronta
il risultato con questo file. Istruzioni: [guida all'installazione](../tutorial).
