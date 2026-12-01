package io.github.hongzio.tailchase

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.DocumentsContract
import java.io.ByteArrayOutputStream
import java.io.File
import java.nio.file.Files
import java.nio.file.StandardCopyOption

internal class TailcatDocuments(private val context: Context) {
    private val settings = context.getSharedPreferences("documents", Context.MODE_PRIVATE)
    private val resolver = context.contentResolver
    private val mirror = File(Tailchase.directory(context), "native-keys")

    fun linked(): Uri? = settings.getString("keyFolder", null)?.let(Uri::parse)

    fun link(folder: Uri) {
        resolver.takePersistableUriPermission(folder, Intent.FLAG_GRANT_READ_URI_PERMISSION)
        val previous = linked()
        if (previous != folder) {
            clearMirror()
            release(previous)
            check(settings.edit().putString("keyFolder", folder.toString()).commit()) { "Could not save the folder link" }
        }
        sync()
    }

    fun unlink() {
        val previous = linked()
        clearMirror()
        check(settings.edit().remove("keyFolder").commit()) { "Could not remove the folder link" }
        release(previous)
    }

    fun sync() {
        val folder = linked() ?: return
        if (resolver.persistedUriPermissions.none { it.uri == folder && it.isReadPermission }) {
            unlink()
            return
        }
        val collection = DocumentsContract.buildChildDocumentsUriUsingTree(folder, DocumentsContract.getTreeDocumentId(folder))
        val seen = mutableSetOf<String>()
        check(mirror.isDirectory || mirror.mkdirs()) { "Could not open the linked key cache" }
        val fields = arrayOf(
            DocumentsContract.Document.COLUMN_DOCUMENT_ID,
            DocumentsContract.Document.COLUMN_DISPLAY_NAME,
            DocumentsContract.Document.COLUMN_MIME_TYPE,
        )
        requireNotNull(resolver.query(collection, fields, null, null, null)) { "Could not read the Tailcat key folder" }.use { entries ->
            while (entries.moveToNext()) {
                val id = entries.getString(0)
                val name = entries.getString(1).orEmpty()
                if (entries.getString(2) == DocumentsContract.Document.MIME_TYPE_DIR ||
                    !name.endsWith(".private.json") || name.contains('/') || name.contains('\\')
                ) continue
                val uri = DocumentsContract.buildDocumentUriUsingTree(folder, id)
                val data = context.readBoundedDocument(uri, 1 shl 20)
                val dest = File(mirror, name)
                if (!dest.isFile || !dest.readBytes().contentEquals(data)) {
                    val temp = File.createTempFile(".key-", ".tmp", mirror)
                    try {
                        temp.writeBytes(data)
                        Files.move(temp.toPath(), dest.toPath(), StandardCopyOption.ATOMIC_MOVE, StandardCopyOption.REPLACE_EXISTING)
                    } finally {
                        temp.delete()
                    }
                }
                seen.add(name)
            }
        }
        mirror.listFiles().orEmpty().filter { it.isFile && it.name.endsWith(".private.json") && it.name !in seen }
            .forEach { check(it.delete()) { "Could not remove the cached key" } }
    }

    private fun clearMirror() {
        mirror.listFiles().orEmpty().filter { it.isFile && it.name.endsWith(".private.json") }
            .forEach { check(it.delete()) { "Could not remove the cached key" } }
    }

    private fun release(uri: Uri?) {
        if (uri != null && resolver.persistedUriPermissions.any { it.uri == uri && it.isReadPermission }) {
            resolver.releasePersistableUriPermission(uri, Intent.FLAG_GRANT_READ_URI_PERMISSION)
        }
    }
}

internal fun Context.readBoundedDocument(uri: Uri, maxBytes: Int): ByteArray =
    requireNotNull(contentResolver.openInputStream(uri)) { "Could not open the document" }.use { source ->
        val target = ByteArrayOutputStream()
        val buffer = ByteArray(8192)
        while (true) {
            val count = source.read(buffer)
            if (count == -1) break
            require(target.size() + count <= maxBytes) { "The selected document is too large" }
            target.write(buffer, 0, count)
        }
        target.toByteArray()
    }
