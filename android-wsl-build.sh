#!/bin/bash
# Сборка debug APK в WSL (временный скрипт).
# Исходники правятся в e:\projects\awgxuibot\android, сборка идёт в ~/awg-android (LF-клон, там работает Makefile).
export JAVA_HOME="$HOME/jdk"
export ANDROID_HOME="$HOME/android/sdk"
export PATH="$JAVA_HOME/bin:$PATH"
if [ ! -d "$HOME/awg-android/.git" ]; then
  rm -rf "$HOME/awg-android"
  git clone --depth 1 --recurse-submodules --shallow-submodules https://github.com/amnezia-vpn/amneziawg-android.git "$HOME/awg-android" || exit 1
fi
SRC=/mnt/e/projects/awgxuibot/android
# только Kotlin/Java/ресурсы/манифест — скрипты и Makefile из клона не трогаем
cp -r "$SRC/ui/src/." "$HOME/awg-android/ui/src/"
cp -r "$SRC/tunnel/src/." "$HOME/awg-android/tunnel/src/"
cd "$HOME/awg-android" || exit 1
chmod +x gradlew
./gradlew --no-daemon --console=plain assembleDebug
echo "BUILD_EXIT=$?"
find "$HOME/awg-android" -name '*.apk' -path '*debug*'
