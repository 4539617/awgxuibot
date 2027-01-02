/*
 * Загрузка списка серверов из бота: по одноразовому коду приложение получает токен,
 * затем со всех серверов из config.yaml бота берёт по одному ключу и создаёт туннели.
 * SPDX-License-Identifier: Apache-2.0
 */
package org.amnezia.awg.botsync

import android.content.Context
import android.util.Log
import org.amnezia.awg.Application
import org.amnezia.awg.backend.Tunnel
import org.amnezia.awg.config.Config
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONObject
import java.io.BufferedReader
import java.io.IOException
import java.io.StringReader
import java.net.HttpURLConnection
import java.net.URL

object BotSync {
    private const val TAG = "AmneziaWG/BotSync"
    private const val PREFS = "botsync"
    private const val K_BASE = "base_url"
    private const val K_TOKEN = "token"
    private const val K_SERVERS = "servers"

    /** Сервер из бота: id в config.yaml, имя туннеля в приложении, подпись. */
    data class Entry(val id: String, val name: String, val label: String)

    private val prefs get() = Application.get().getSharedPreferences(PREFS, Context.MODE_PRIVATE)

    fun isLoggedIn() = !prefs.getString(K_TOKEN, null).isNullOrEmpty()

    /** Серверы бота в порядке config.yaml — в этом порядке работает автопереключение. */
    fun entries(): List<Entry> {
        val raw = prefs.getString(K_SERVERS, null) ?: return emptyList()
        return try {
            val arr = JSONArray(raw)
            (0 until arr.length()).map {
                val o = arr.getJSONObject(it)
                Entry(o.getString("id"), o.getString("name"), o.getString("label"))
            }
        } catch (e: Exception) {
            emptyList()
        }
    }

    private fun saveEntries(list: List<Entry>) {
        val arr = JSONArray()
        list.forEach { arr.put(JSONObject().put("id", it.id).put("name", it.name).put("label", it.label)) }
        prefs.edit().putString(K_SERVERS, arr.toString()).apply()
    }

    private val LINK = Regex("^(https?://[^\\s]+?)/a/([A-Za-z0-9]+)/?$")

    /** Это строка входа из бота (например, считанная из QR-кода)? */
    fun isBotLink(text: String?) = text != null && LINK.matches(text.trim())

    /** Вход по строке из бота вида https://host:8088/a/ABCD2345. Возвращает итог синхронизации. */
    suspend fun activate(link: String): Result {
        val m = LINK.find(link.trim())
            ?: throw IllegalArgumentException("Неверная строка. Ожидается https://хост:порт/a/КОД")
        val base = m.groupValues[1]
        val json = request("POST", "$base/app/v1/activate", null, JSONObject().put("code", m.groupValues[2]))
        prefs.edit().putString(K_BASE, base).putString(K_TOKEN, json.getString("token")).apply()
        return apply(json.getJSONArray("servers"))
    }

    private val PAIR = Regex("^${Regex.escape(TvPair.SCHEME)}([0-9.]+:\\d+)/(\\d{6})$")

    fun isPairCode(text: String?) = text != null && PAIR.matches(text.trim())

    /** Телефон: отдать ТВ вход в бота. [qr] — содержимое QR с экрана ТВ (cwgpair://ip:порт/PIN). */
    suspend fun sendToTv(qr: String) {
        val m = PAIR.find(qr.trim()) ?: throw IllegalArgumentException("Это не QR с экрана ТВ")
        val base = prefs.getString(K_BASE, null)
        val token = prefs.getString(K_TOKEN, null)
        if (base == null || token == null) throw IllegalStateException("Сначала войдите по коду из бота")
        val dev = request("POST", "$base/app/v1/device", token, JSONObject())
        request(
            "POST", "http://${m.groupValues[1]}/pair", null,
            JSONObject().put("pin", m.groupValues[2]).put("base", base).put("token", dev.getString("token"))
        )
    }

    /** ТВ: принять вход, присланный телефоном, и загрузить серверы. */
    suspend fun adopt(base: String, token: String): Result {
        prefs.edit().putString(K_BASE, base).putString(K_TOKEN, token).apply()
        return refresh()
    }

    /** Обновить список серверов и ключи (новые серверы добавятся, удалённые уберутся). */
    suspend fun refresh(): Result {
        val base = prefs.getString(K_BASE, null)
        val token = prefs.getString(K_TOKEN, null)
        if (base == null || token == null) throw IllegalStateException("Сначала войдите по коду из бота")
        return apply(request("GET", "$base/app/v1/servers", token, null).getJSONArray("servers"))
    }

    data class Result(val synced: Int, val failed: Int, val entries: List<Entry>)

    private suspend fun request(method: String, url: String, token: String?, body: JSONObject?): JSONObject =
        withContext(Dispatchers.IO) {
            val c = URL(url).openConnection() as HttpURLConnection
            try {
                c.requestMethod = method
                c.connectTimeout = 10_000
                c.readTimeout = 60_000 // бот создаёт ключи на всех серверах
                if (token != null) c.setRequestProperty("Authorization", "Bearer $token")
                if (body != null) {
                    c.doOutput = true
                    c.setRequestProperty("Content-Type", "application/json")
                    c.outputStream.use { it.write(body.toString().toByteArray()) }
                }
                val code = c.responseCode
                val text = (if (code in 200..299) c.inputStream else c.errorStream)
                    ?.bufferedReader()?.use { it.readText() } ?: ""
                val json = try { JSONObject(text) } catch (e: Exception) { JSONObject() }
                if (code !in 200..299)
                    throw IOException(json.optString("error", "HTTP $code"))
                json
            } finally {
                c.disconnect()
            }
        }

    private fun tunnelName(label: String, id: String, taken: Set<String>): String {
        val clean = { s: String -> s.replace(Regex("[^A-Za-z0-9_=+.-]"), "") }
        var base = clean(label.trim().substringBefore(' ')).take(12)
        if (base.isEmpty()) base = clean(id).take(12)
        if (base.isEmpty()) base = "srv"
        var name = base
        var n = 2
        while (taken.contains(name) || Tunnel.isNameInvalid(name)) name = "$base-${n++}"
        return name
    }

    private suspend fun apply(servers: JSONArray): Result {
        val manager = Application.getTunnelManager()
        val tunnels = manager.getTunnels()
        val old = entries().associateBy { it.id }
        val taken = HashSet<String>(tunnels.map { it.name })
        val result = ArrayList<Entry>()
        var synced = 0
        var failed = 0
        val seen = HashSet<String>()
        for (i in 0 until servers.length()) {
            val s = servers.getJSONObject(i)
            val id = s.getString("id")
            val label = s.optString("label", id)
            seen.add(id)
            val prev = old[id]
            val name = prev?.name ?: tunnelName(label, id, taken).also { taken.add(it) }
            val conf = s.optString("config", "")
            if (conf.isEmpty()) {
                failed++
                Log.w(TAG, "Сервер $id недоступен: ${s.optString("error")}")
                if (prev != null && tunnels[prev.name] != null) result.add(prev.copy(label = label))
                continue
            }
            try {
                val config = Config.parse(BufferedReader(StringReader(conf)))
                val existing = tunnels[name]
                if (existing == null) manager.create(name, config)
                else if (existing.getConfigAsync() != config) existing.setConfigAsync(config)
                result.add(Entry(id, name, label))
                synced++
            } catch (e: Exception) {
                failed++
                Log.e(TAG, "Не удалось применить конфиг $id", e)
            }
        }
        // серверы, которых больше нет в config.yaml бота — убираем
        for ((id, e) in old) {
            if (seen.contains(id)) continue
            try { tunnels[e.name]?.deleteAsync() } catch (ex: Exception) { Log.e(TAG, "delete ${e.name}", ex) }
        }
        saveEntries(result)
        return Result(synced, failed, result)
    }
}
