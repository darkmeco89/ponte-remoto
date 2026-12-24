#!/bin/bash
# Uso: VT_API_KEY=... virustotal.sh file...   Stampa una tabella con l'esito, qualunque sia.
set -euo pipefail
API=https://www.virustotal.com/api/v3
vt() { curl -fsS --retry 4 --retry-delay 20 -H @<(printf 'x-apikey: %s' "$VT_API_KEY") "$@"; }
printf '\n## VirusTotal\n\n| File | Segnalazioni | Risultato completo |\n|---|---|---|\n'
for f in "$@"; do
  sha=$(sha256sum "$f" | cut -d' ' -f1)
  id=$(vt -F "file=@$f" "$API/files" | jq -r .data.id)
  for _ in $(seq 30); do
    sleep 20
    r=$(vt "$API/analyses/$id")
    [ "$(jq -r .data.attributes.status <<<"$r")" = completed ] && break
  done
  esito=$(jq -r 'if .data.attributes.status == "completed" then .data.attributes.stats | "\(.malicious + .suspicious) su \(.malicious + .suspicious + .undetected + .harmless)" else "analisi in corso" end' <<<"$r")
  echo "| \`$(basename "$f")\` | $esito | [apri](https://www.virustotal.com/gui/file/$sha) |"
done
printf '\nScansione del %s. I programmi di controllo remoto senza firma a pagamento possono ricevere falsi allarmi.\n' "$(date -u +%F)"
