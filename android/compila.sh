#!/bin/bash
# Crea l'apk con i soli strumenti dell'SDK Android (serve ANDROID_SDK con platform 35 e build-tools 35).
set -euo pipefail
cd "$(dirname "$0")"
: "${ANDROID_SDK:?imposta ANDROID_SDK}"
BT="$ANDROID_SDK/build-tools/35.0.0"; JAR="$ANDROID_SDK/platforms/android-35/android.jar"; M=app/src/main
VC=${VERSION_CODE:-7}; VN=${VERSION_NAME:-1.4.0}
rm -rf build; mkdir -p build/{gen,cls,dex}
"$BT/aapt2" compile --dir $M/res -o build/res.zip
"$BT/aapt2" link -o build/base.apk -I "$JAR" --manifest $M/AndroidManifest.xml -A $M/assets --java build/gen \
  --min-sdk-version 26 --target-sdk-version 35 --version-code "$VC" --version-name "$VN" build/res.zip
javac -nowarn --release 11 -cp "$JAR" -d build/cls $(find $M/java build/gen -name '*.java')
"$BT/d8" --release --min-api 26 --lib "$JAR" --output build/dex $(find build/cls -name '*.class')
(cd build/dex && zip -q ../base.apk classes.dex)
"$BT/zipalign" -f 4 build/base.apk build/allineato.apk
# La firma identifica l'app: conserva la cartella "firma", serve per ogni aggiornamento.
if [ ! -f firma/chiave.jks ]; then
  mkdir -p firma; (umask 077; head -c 18 /dev/urandom | base64 | tr -d '/+=\n' > firma/password.txt)
  keytool -genkeypair -keystore firma/chiave.jks -storepass:file firma/password.txt -alias ponte -keyalg RSA -keysize 3072 -validity 12000 -dname "CN=Ponte Remoto" 2>/dev/null
fi
"$BT/apksigner" sign --ks firma/chiave.jks --ks-pass file:firma/password.txt --out ../dist/PonteRemoto.apk build/allineato.apk
rm -f ../dist/*.idsig; rm -rf build
"$BT/apksigner" verify ../dist/PonteRemoto.apk && ls -l ../dist/PonteRemoto.apk
