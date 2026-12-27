@file:OptIn(kotlin.js.ExperimentalWasmJsInterop::class)

package com.fanjv.netproxy.core.api

import kotlinx.coroutines.channels.awaitClose
import kotlinx.coroutines.flow.buffer
import kotlinx.coroutines.flow.callbackFlow
import kotlinx.coroutines.flow.collect
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.serialization.json.JsonObject
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

class BrowserModuleTransport : ModuleApiTransport {
    private var connection: ApiConnection? = null

    override suspend fun reconnect(candidate: ApiConnection): ModuleApiResponse {
        val validated = candidate.validate()
        val response = fetch(validated, "/info", method = "GET")
        val info = moduleCodec.decode(response.status, response)
        if (info.code != "api.info") throw ModuleApiException("api.invalid_response", "Not a NetProxy API")
        connection = validated
        return info
    }

    override suspend fun <T> request(
        method: String, path: String, body: JsonObject?, query: Map<String, String>,
        mutation: Boolean, decode: (Int, ModuleResponseBody) -> T,
    ): T {
        val response = fetch(activeConnection(), path, query, method, body, timeout = moduleRequestTimeout(path, mutation))
        return decode(response.status, response)
    }

    override suspend fun image(path: String): ByteArray {
        val response = fetch(activeConnection(), path, kind = "image", timeout = 15_000)
        val bytes = response.bytes ?: run {
            moduleCodec.decode(response.status, response)
            throw ModuleApiException("api.image_failed", "Cannot read application icon")
        }
        return ByteArray(byteLength(bytes)) { byteAt(bytes, it).toByte() }
    }

    override suspend fun download(path: String, query: Map<String, String>, destination: ModuleDownloadTarget) {
        val response = fetch(activeConnection(), path, query, kind = "download", filename = destination.name, timeout = 150_000)
        if (response.status !in 200..299) moduleCodec.decode(response.status, response)
    }

    override suspend fun watch(topics: Set<String>, consume: suspend (ModuleEvent) -> Unit) {
        val target = activeConnection()
        val url = target.endpoint("/events", eventQuery(topics))
        callbackFlow {
            val handle = watchBrowser(url, target.secret, RESPONSE_LIMIT,
                { name, content -> name in topics && trySend(ModuleEvent(name, content)).isSuccess },
                { close(ModuleApiException("api.disconnected", "The event stream disconnected")) })
            awaitClose { abort(handle) }
        }.buffer(8).collect { consume(it) }
    }

    private fun activeConnection(): ApiConnection =
        connection ?: throw ModuleApiException("api.connection_failed", "Connect to a NetProxy API first")

    private suspend fun fetch(
        target: ApiConnection, path: String, query: Map<String, String> = emptyMap(), method: String = "GET",
        body: JsonObject? = null, kind: String = "json", filename: String = "", timeout: Int = 5_000,
    ): BrowserResponse = suspendCancellableCoroutine { continuation ->
        val limit = when (kind) {
            "download" -> DIAGNOSTIC_LIMIT
            "image" -> ICON_LIMIT
            else -> RESPONSE_LIMIT
        }
        val handle = requestBrowser(target.endpoint(path, query), target.secret, method, body?.toString(), kind, filename, timeout, limit,
            { status, content, bytes -> continuation.resume(BrowserResponse(status, content, bytes)) },
            { continuation.resumeWithException(ModuleApiException("api.connection_failed", "Cannot connect to the NetProxy API")) })
        continuation.invokeOnCancellation { abort(handle) }
    }

    private class BrowserResponse(val status: Int, override val text: String, val bytes: JsAny?) : ModuleResponseBody()
}


@JsFun("(handle) => handle.abort()")
private external fun abort(handle: JsAny)

@JsFun("(bytes) => bytes.length")
private external fun byteLength(bytes: JsAny): Int

@JsFun("(bytes, index) => bytes[index]")
private external fun byteAt(bytes: JsAny, index: Int): Int

@JsFun("""(url, secret, method, body, kind, filename, timeout, limit, receive, fail) => {
    const controller = new AbortController();
    const headers = {};
    if (secret) headers.Authorization = 'Bearer ' + secret;
    if (body !== null) headers['Content-Type'] = 'application/json';
    const timer = setTimeout(() => controller.abort(), timeout);
    (async () => {
        const response = await fetch(url, {
            method, headers, body, credentials: 'omit', redirect: 'error', signal: controller.signal
        });
        const output = response.ok ? kind : 'json';
        const mime = (response.headers.get('Content-Type') || '').split(';')[0].trim();
        if ((output === 'image' && mime !== 'image/png') ||
            (output === 'download' && mime !== 'application/gzip')) throw new Error('Invalid response type');
        if (!response.ok) limit = Math.min(limit, 65536);
        if (!response.body || Number(response.headers.get('Content-Length')) > limit) throw new Error('Invalid length');
        const reader = response.body.getReader();
        const decoder = output === 'json' ? new TextDecoder() : null;
        const chunks = [];
        let length = 0;
        try {
            for (;;) {
                const {value, done} = await reader.read();
                if (done) break;
                length += value.byteLength;
                if (length > limit) throw new Error('Response too large');
                chunks.push(decoder ? decoder.decode(value, {stream: true}) : value);
            }
        } finally { reader.releaseLock(); }
        if (decoder) {
            chunks.push(decoder.decode());
            receive(response.status, chunks.join(''), null);
        } else if (output === 'download') {
            const blob = new Blob(chunks, {type: mime});
            if (!length) throw new Error('Empty response');
            const link = document.createElement('a');
            link.href = URL.createObjectURL(blob);
            link.download = filename;
            link.click();
            setTimeout(() => URL.revokeObjectURL(link.href), 1000);
            receive(response.status, '', null);
        } else {
            if (chunks.length === 1) return receive(response.status, '', chunks[0]);
            const bytes = new Uint8Array(length);
            let offset = 0;
            for (const chunk of chunks) { bytes.set(chunk, offset); offset += chunk.length; }
            receive(response.status, '', bytes);
        }
    })().catch(() => { controller.abort(); fail(); }).finally(() => clearTimeout(timer));
    return controller;
}""")
private external fun requestBrowser(
    url: String, secret: String, method: String, body: String?, kind: String, filename: String, timeout: Int, limit: Int,
    receive: (Int, String, JsAny?) -> Unit, fail: () -> Unit,
): JsAny

@JsFun("""(url, secret, limit, receive, finish) => {
    const controller = new AbortController();
    const headers = secret ? {Authorization: 'Bearer ' + secret} : {};
    let timer;
    const resetTimeout = () => {
        clearTimeout(timer);
        timer = setTimeout(() => controller.abort(), 30000);
    };
    resetTimeout();
    (async () => {
        const response = await fetch(url, {headers, credentials: 'omit', redirect: 'error', signal: controller.signal});
        if (!response.ok || !response.body || !/^text\/event-stream(?:;|$)/i.test(response.headers.get('Content-Type') || '')) return;
        const decoder = new TextDecoder('utf-8', {fatal: true});
        const reader = response.body.getReader();
        let pending = '', name = '', data = '', size = 0;
        try {
            for (;;) {
                const {value, done} = await reader.read();
                if (done) return;
                resetTimeout();
                // 只扫描新到的字节，保留跨块的 UTF-8 字符和未结束的行。
                let start = 0;
                while (start < value.length) {
                    const end = value.indexOf(10, start);
                    const stop = end < 0 ? value.length : end + 1;
                    size += stop - start;
                    if (size > limit) return;
                    pending += decoder.decode(value.subarray(start, end < 0 ? stop : end), {stream: end < 0});
                    if (end < 0) break;
                    const line = pending.endsWith('\r') ? pending.slice(0, -1) : pending;
                    pending = '';
                    start = stop;
                    if (line === '') {
                        size = 0;
                        if (data && !receive(name, data)) return;
                        name = data = '';
                    } else if (line.startsWith('event:')) {
                        name = line.slice(6).replace(/^ /, '');
                    } else if (line.startsWith('data:')) {
                        data += (data ? '\n' : '') + line.slice(5).replace(/^ /, '');
                    }
                }
            }
        } finally { reader.releaseLock(); }
    })().catch(() => {}).finally(() => { clearTimeout(timer); controller.abort(); finish(); });
    return controller;
}""")
private external fun watchBrowser(url: String, secret: String, limit: Int, receive: (String, String) -> Boolean, finish: () -> Unit): JsAny
