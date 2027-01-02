/*
 * Автопереключение между серверами бота: пока включён один из туннелей, полученных из бота,
 * раз в несколько секунд проверяем, ходит ли трафик через VPN. Если связи нет несколько
 * проверок подряд — выключаем текущий туннель и включаем следующий (по кругу, в порядке config.yaml).
 * SPDX-License-Identifier: Apache-2.0
 */
package org.amnezia.awg.botsync

import android.util.Log
import android.widget.Toast
import org.amnezia.awg.Application
import org.amnezia.awg.backend.Tunnel
import org.amnezia.awg.util.applicationScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.net.HttpURLConnection
import java.net.URL

object Failover {
    private const val TAG = "AmneziaWG/Failover"
    private const val INTERVAL_MS = 5_000L      // период проверки
    private const val GRACE_MS = 12_000L        // после включения туннеля даём время на handshake
    private const val FAILS_TO_SWITCH = 3       // столько проверок подряд без связи → переключаемся
    private const val PROBE_TIMEOUT_MS = 3_500
    private val PROBES = listOf(
        "http://connectivitycheck.gstatic.com/generate_204",
        "http://cp.cloudflare.com/generate_204",
    )

    private const val REFRESH_COOLDOWN_MS = 5 * 60_000L // не чаще раза в 5 минут

    private var started = false
    private var lastRefresh = 0L
    private var switchesInRow = 0   // переключений подряд без восстановления связи

    fun start() {
        if (started) return
        started = true
        val scope = Application.get().applicationScope
        scope.launch { refreshQuietly() } // при запуске приложения подтягиваем актуальный список серверов
        scope.launch { loop() }
    }

    /** Обновить список серверов из бота (если выполнен вход). Ошибки не показываем. */
    private suspend fun refreshQuietly(): Boolean {
        if (!BotSync.isLoggedIn()) return false
        val now = System.currentTimeMillis()
        if (now - lastRefresh < REFRESH_COOLDOWN_MS) return false
        lastRefresh = now
        return try {
            val r = BotSync.refresh()
            Log.i(TAG, "Список серверов обновлён: ${r.synced} ок, ${r.failed} с ошибкой")
            true
        } catch (e: Exception) {
            Log.w(TAG, "Не удалось обновить список серверов: ${e.message}")
            false
        }
    }

    private suspend fun loop() {
        var current: String? = null
        var upSince = 0L
        var fails = 0
        while (true) {
            delay(INTERVAL_MS)
            try {
                val entries = BotSync.entries()
                if (entries.size < 2) { current = null; continue }
                val tunnels = Application.getTunnelManager().getTunnels()
                val active = entries.firstOrNull { tunnels[it.name]?.state == Tunnel.State.UP }
                if (active == null) { current = null; continue } // пользователь выключил VPN
                val now = System.currentTimeMillis()
                if (active.name != current) { current = active.name; upSince = now; fails = 0 }
                if (probe()) { fails = 0; switchesInRow = 0; continue }
                if (now - upSince < GRACE_MS) continue
                if (++fails < FAILS_TO_SWITCH) continue
                fails = 0
                switchToNext(entries, active)
                current = null
            } catch (e: Exception) {
                Log.e(TAG, "Ошибка проверки связи", e)
            }
        }
    }

    private suspend fun switchToNext(entries: List<BotSync.Entry>, active: BotSync.Entry) {
        var tunnels = Application.getTunnelManager().getTunnels()
        // Прошли по всем серверам и связи нет нигде — вероятно, список/ключи устарели.
        // Обновляем список: запрос идёт мимо VPN, поэтому сначала выключаем туннель.
        if (++switchesInRow >= entries.size) {
            switchesInRow = 0
            tunnels[active.name]?.setStateAsync(Tunnel.State.DOWN)
            if (refreshQuietly()) {
                val fresh = BotSync.entries()
                tunnels = Application.getTunnelManager().getTunnels()
                fresh.firstNotNullOfOrNull { tunnels[it.name] }?.setStateAsync(Tunnel.State.UP)
                Toast.makeText(Application.get(), "Список серверов обновлён", Toast.LENGTH_LONG).show()
                return
            }
        }
        val from = entries.indexOf(active)
        val next = (1 until entries.size).map { entries[(from + it) % entries.size] }
            .firstOrNull { tunnels[it.name] != null } ?: return
        Log.w(TAG, "Нет связи через ${active.label} — переключаемся на ${next.label}")
        tunnels[active.name]?.setStateAsync(Tunnel.State.DOWN)
        delay(500)
        tunnels[next.name]?.setStateAsync(Tunnel.State.UP)
        Toast.makeText(Application.get(), "Нет связи: ${active.label} → ${next.label}", Toast.LENGTH_LONG).show()
    }

    /** Трафик приложения идёт через VPN, поэтому успешный запрос = туннель работает. */
    private suspend fun probe(): Boolean = withContext(Dispatchers.IO) {
        PROBES.any { url ->
            try {
                val c = URL(url).openConnection() as HttpURLConnection
                try {
                    c.connectTimeout = PROBE_TIMEOUT_MS
                    c.readTimeout = PROBE_TIMEOUT_MS
                    c.instanceFollowRedirects = false
                    c.responseCode in 200..399
                } finally {
                    c.disconnect()
                }
            } catch (e: Exception) {
                false
            }
        }
    }
}
