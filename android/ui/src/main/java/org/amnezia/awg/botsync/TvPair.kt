/*
 * Передача входа в бота с телефона на ТВ по локальной сети: ТВ показывает QR (адрес + PIN) и ждёт
 * один запрос POST /pair {pin, base, token}. Телефон до этого получает у бота отдельный токен для ТВ.
 * SPDX-License-Identifier: Apache-2.0
 */
package org.amnezia.awg.botsync

import android.app.UiModeManager
import android.content.Context
import android.content.res.Configuration
import android.graphics.Bitmap
import android.graphics.Color
import com.google.zxing.BarcodeFormat
import com.google.zxing.qrcode.QRCodeWriter
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.io.InputStream
import java.net.Inet4Address
import java.net.NetworkInterface
import java.net.ServerSocket
import java.net.Socket
import java.net.SocketTimeoutException
import java.security.SecureRandom

object TvPair {
    const val SCHEME = "cwgpair://"
    private const val LIFETIME_MS = 5 * 60_000L
    private const val MAX_BAD_PINS = 3

    fun isTv(ctx: Context): Boolean =
        (ctx.getSystemService(Context.UI_MODE_SERVICE) as? UiModeManager)?.currentModeType ==
            Configuration.UI_MODE_TYPE_TELEVISION

    /** IPv4 адрес в локальной сети (Wi-Fi или Ethernet). */
    fun localIp(): String? = NetworkInterface.getNetworkInterfaces().toList()
        .filter { it.isUp && !it.isLoopback }
        .flatMap { it.inetAddresses.toList() }
        .firstOrNull { it is Inet4Address && it.isSiteLocalAddress }
        ?.hostAddress

    fun qrBitmap(text: String, size: Int = 512): Bitmap {
        val m = QRCodeWriter().encode(text, BarcodeFormat.QR_CODE, size, size)
        val bmp = Bitmap.createBitmap(size, size, Bitmap.Config.ARGB_8888)
        for (x in 0 until size) for (y in 0 until size) bmp.setPixel(x, y, if (m[x, y]) Color.BLACK else Color.WHITE)
        return bmp
    }

    /** Одноразовый приёмник на ТВ. [onPaired] вызывается из фонового потока. */
    class Receiver(private val onPaired: (base: String, token: String) -> Unit) {
        private val server = ServerSocket(0)
        val pin = "%06d".format(SecureRandom().nextInt(1_000_000))
        val port get() = server.localPort
        @Volatile private var done = false

        fun qrText(ip: String) = "$SCHEME$ip:$port/$pin"

        fun start() {
            server.soTimeout = 1000
            Thread({
                val end = System.currentTimeMillis() + LIFETIME_MS
                var bad = 0
                while (!done && System.currentTimeMillis() < end && bad < MAX_BAD_PINS) {
                    val s = try {
                        server.accept()
                    } catch (e: SocketTimeoutException) {
                        continue
                    } catch (e: Exception) {
                        break
                    }
                    if (!handle(s)) bad++
                }
                stop()
            }, "tv-pair").start()
        }

        fun stop() {
            done = true
            try { server.close() } catch (_: Exception) {}
        }

        private fun handle(s: Socket): Boolean = s.use {
            it.soTimeout = 5000
            var ok = false
            var status = "400 Bad Request"
            try {
                val input = it.getInputStream()
                val head = readHead(input)
                val len = Regex("(?i)content-length:\\s*(\\d+)").find(head)?.groupValues?.get(1)?.toInt() ?: 0
                if (head.startsWith("POST /pair") && len in 1..8192) {
                    val body = JSONObject(String(input.readNBytes(len)))
                    if (body.optString("pin") == pin) {
                        status = "200 OK"
                        ok = true
                        done = true
                        onPaired(body.getString("base"), body.getString("token"))
                    } else status = "403 Forbidden"
                }
            } catch (_: Exception) {
            }
            val resp = "{\"ok\":$ok}"
            try {
                it.getOutputStream().write(
                    ("HTTP/1.1 $status\r\nContent-Type: application/json\r\nContent-Length: ${resp.length}\r\n" +
                        "Connection: close\r\n\r\n$resp").toByteArray()
                )
            } catch (_: Exception) {
            }
            ok
        }

        private fun readHead(input: InputStream): String {
            val buf = ByteArrayOutputStream()
            while (buf.size() < 8192) {
                val b = input.read()
                if (b < 0) break
                buf.write(b)
                if (buf.size() >= 4 && buf.toString().endsWith("\r\n\r\n")) break
            }
            return buf.toString()
        }
    }
}
