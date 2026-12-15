package com.honeyraccoon.pixelkvm

import android.util.Log
import org.json.JSONObject
import java.io.BufferedInputStream
import java.io.OutputStream
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

/**
 * Localhost-only (127.0.0.1) HTTP server bridging Camera2 frames and controls
 * to the Go pixel-kvm daemon. Never binds to 0.0.0.0 or rndis0/ncm0.
 */
class LocalControlServer(
    private val port: Int,
    private val onControlsUpdated: (BridgeControls) -> Unit,
    private val latestFrameProvider: () -> ByteArray?,
    private val controlsProvider: () -> BridgeControls,
) {
    private val tag = "PixelKVMBridgeHTTP"
    private val running = AtomicBoolean(false)
    private val pool = Executors.newCachedThreadPool()
    private var serverSocket: ServerSocket? = null

    fun start() {
        if (!running.compareAndSet(false, true)) return
        pool.execute {
            try {
                val sock = ServerSocket(port, 16, InetAddress.getByName("127.0.0.1"))
                serverSocket = sock
                Log.i(tag, "Listening on 127.0.0.1:$port")
                while (running.get()) {
                    val client = sock.accept()
                    pool.execute { handleClient(client) }
                }
            } catch (e: Exception) {
                if (running.get()) {
                    Log.e(tag, "Server loop error", e)
                }
            }
        }
    }

    fun stop() {
        running.set(false)
        try {
            serverSocket?.close()
        } catch (_: Exception) {
        }
        pool.shutdownNow()
    }

    private fun handleClient(socket: Socket) {
        socket.use { s ->
            val input = BufferedInputStream(s.getInputStream())
            val output = s.getOutputStream()
            val headerBytes = readUntilHeadersEnd(input) ?: return
            val headerText = String(headerBytes, Charsets.UTF_8)
            val lines = headerText.split("\r\n")
            val requestLine = lines.firstOrNull()?.split(" ") ?: return
            if (requestLine.size < 2) return
            val method = requestLine[0]
            val path = requestLine[1].substringBefore("?")

            val contentLength = lines
                .firstOrNull { it.lowercase().startsWith("content-length:") }
                ?.substringAfter(":")
                ?.trim()
                ?.toIntOrNull() ?: 0

            when {
                method == "POST" && path == "/controls" -> {
                    val body = ByteArray(contentLength)
                    var read = 0
                    while (read < contentLength) {
                        val n = input.read(body, read, contentLength - read)
                        if (n <= 0) break
                        read += n
                    }
                    val json = JSONObject(String(body, Charsets.UTF_8))
                    val cur = controlsProvider()
                    val updated = cur.copy(
                        resolution = json.optString("resolution", cur.resolution),
                        width = json.optInt("width", cur.width),
                        height = json.optInt("height", cur.height),
                        fps = json.optInt("fps", cur.fps),
                        focusLock = json.optBoolean("focusLock", cur.focusLock),
                        exposureLock = json.optBoolean("exposureLock", cur.exposureLock),
                        zoom = json.optDouble("zoom", cur.zoom),
                    )
                    onControlsUpdated(updated)
                    writeResponse(output, 200, "application/json", """{"status":"ok"}""".toByteArray())
                }

                method == "GET" && path == "/snapshot.jpg" -> {
                    val frame = latestFrameProvider()
                    if (frame != null) {
                        writeResponse(output, 200, "image/jpeg", frame)
                    } else {
                        writeResponse(output, 503, "text/plain", "no frame yet".toByteArray())
                    }
                }

                method == "GET" && path == "/stream" -> {
                    streamMJPEG(output)
                }

                else -> {
                    writeResponse(output, 404, "text/plain", "not found".toByteArray())
                }
            }
        }
    }

    private fun streamMJPEG(output: OutputStream) {
        val boundary = "pixelkvmframe"
        val headers = (
            "HTTP/1.1 200 OK\r\n" +
                "Content-Type: multipart/x-mixed-replace; boundary=$boundary\r\n" +
                "Cache-Control: no-store\r\n\r\n"
            ).toByteArray()
        output.write(headers)
        output.flush()

        while (running.get()) {
            val frame = latestFrameProvider()
            val fps = controlsProvider().fps.coerceIn(5, 30)
            if (frame != null) {
                val partHeader = (
                    "--$boundary\r\n" +
                        "Content-Type: image/jpeg\r\n" +
                        "Content-Length: ${frame.size}\r\n\r\n"
                    ).toByteArray()
                output.write(partHeader)
                output.write(frame)
                output.write("\r\n".toByteArray())
                output.flush()
            }
            Thread.sleep((1000L / fps).coerceAtLeast(33L))
        }
    }

    private fun writeResponse(output: OutputStream, status: Int, contentType: String, body: ByteArray) {
        val statusText = when (status) {
            200 -> "OK"
            404 -> "Not Found"
            503 -> "Service Unavailable"
            else -> "Error"
        }
        val header = (
            "HTTP/1.1 $status $statusText\r\n" +
                "Content-Type: $contentType\r\n" +
                "Content-Length: ${body.size}\r\n" +
                "Connection: close\r\n\r\n"
            ).toByteArray()
        output.write(header)
        output.write(body)
        output.flush()
    }

    private fun readUntilHeadersEnd(input: BufferedInputStream): ByteArray? {
        val buf = ArrayList<Byte>(512)
        while (buf.size < 16384) {
            val b = input.read()
            if (b == -1) return null
            buf.add(b.toByte())
            val n = buf.size
            if (n >= 4 &&
                buf[n - 4] == '\r'.code.toByte() &&
                buf[n - 3] == '\n'.code.toByte() &&
                buf[n - 2] == '\r'.code.toByte() &&
                buf[n - 1] == '\n'.code.toByte()
            ) {
                return buf.toByteArray()
            }
        }
        return null
    }
}
