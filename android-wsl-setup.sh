#!/bin/bash
# Установка Android SDK в WSL (временный скрипт для локальной сборки)
export JAVA_HOME="$HOME/jdk"
export ANDROID_HOME="$HOME/android/sdk"
M="$ANDROID_HOME/cmdline-tools/latest/bin/sdkmanager"
yes | "$M" --sdk_root="$ANDROID_HOME" --licenses > /dev/null
"$M" --sdk_root="$ANDROID_HOME" "platform-tools" "platforms;android-36" "build-tools;36.0.0" "cmake;3.22.1" "ndk;26.1.10909125"
echo SETUP_DONE
