package io.github.hongzio.tailchase

import android.net.Uri
import android.text.InputType
import android.view.View
import android.view.WindowManager
import android.view.inputmethod.EditorInfo
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.ScrollView
import java.nio.ByteBuffer
import java.nio.CharBuffer
import java.nio.charset.CodingErrorAction
import java.util.concurrent.Executors
import mobile.SSHConnection
import mobile.SSHObserver

internal class SshConsole(
    private val activity: MainActivity,
    private val alias: String,
    private val clients: List<String>,
    private val sshKeys: List<String>,
) {
    private data class Credentials(
        val user: String,
        val client: String,
        val password: String,
        val passphrase: String,
        val key: Uri?,
        val savedKey: String?,
    )

    fun open() {
        val form = activity.form()
        val username = form.input("SSH username")
        val key = form.select("Tailcat client key", listOf("Ephemeral") + clients)
        val sshIdentity = form.select("SSH identity", listOf("None", "Private key file") + sshKeys.map { "Saved · $it" })
        val password = form.password("SSH password (optional)")
        val passphrase = form.password("SSH private key passphrase (optional)")
        var sshKey: Uri? = null
        form.button("Select SSH private key (optional)") {
            activity.openDocument {
                sshKey = it
                sshIdentity.setSelection(1)
            }
        }
        form.show("SSH · $alias", "Connect", secure = true) {
            val user = username.text.toString().trim()
            if (user.isEmpty()) {
                activity.error("Enter the SSH username.")
                return@show
            }
            val position = sshIdentity.selectedItemPosition
            val file = if (position == 1) sshKey else null
            if (position == 1 && file == null) {
                activity.error("Select an SSH private key file.")
                return@show
            }
            val client = if (key.selectedItemPosition == 0) "" else key.selectedItem.toString()
            val saved = sshKeys.getOrNull(position - 2)
            connect(Credentials(user, client, password.text.toString(), passphrase.text.toString(), file, saved), "")
        }
    }

    private fun connect(credentials: Credentials, fingerprint: String) {
        val fields = activity.column()
        val status = activity.label("Connecting…", 12f, activity.console.cyan)
        val transcript = activity.label("", 13f).apply {
            setTextIsSelectable(true)
            setPadding(activity.dp(10), activity.dp(9), activity.dp(10), activity.dp(9))
        }
        val scroll = ScrollView(activity).apply {
            background = activity.console.frame(activity.console.black)
            setPadding(1, 1, 1, 1)
            addView(transcript)
        }
        val input = EditText(activity).apply {
            hint = "SSH input"
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS
            isSingleLine = true
            isEnabled = false
            imeOptions = EditorInfo.IME_ACTION_SEND
            importantForAutofill = View.IMPORTANT_FOR_AUTOFILL_NO
            activity.console.input(this)
        }
        val sendKeys = Executors.newSingleThreadExecutor()
        var connection: SSHConnection? = null
        var closed = false
        var dismissed = false
        val sessionOutput = StringBuilder()
        val decoder = Charsets.UTF_8.newDecoder().onMalformedInput(CodingErrorAction.REPLACE)
            .onUnmappableCharacter(CodingErrorAction.REPLACE)
        var remainder = byteArrayOf()
        fun send(value: String) {
            val session = connection ?: return
            sendKeys.execute { runCatching { session.write(value.toByteArray(Charsets.UTF_8)) } }
        }
        fun sendLine() {
            send(input.text.toString() + "\n")
            input.setText("")
        }
        input.setOnEditorActionListener { _, action, _ ->
            if (action == EditorInfo.IME_ACTION_SEND) { sendLine(); true } else false
        }
        fields.setPadding(activity.dp(18), activity.dp(6), activity.dp(18), activity.dp(8))
        fields.addView(status)
        val height = minOf(activity.dp(290), activity.resources.displayMetrics.heightPixels / 3)
        fields.addView(scroll, LinearLayout.LayoutParams(-1, height).apply {
            topMargin = activity.dp(8)
            bottomMargin = activity.dp(8)
        })
        fields.addView(activity.row().apply {
            addView(input, LinearLayout.LayoutParams(0, -2, 1f))
            addView(activity.button("Send", ConsoleButton.PRIMARY) { sendLine() })
        })
        fields.addView(activity.row().apply {
            listOf("Ctrl+C" to "\u0003", "Tab" to "\t", "Esc" to "\u001b", "↑" to "\u001b[A", "↓" to "\u001b[B")
                .forEach { (title, value) ->
                    addView(activity.button(title, compact = true) { send(value) }, LinearLayout.LayoutParams(0, -2, 1f).apply {
                        marginEnd = activity.dp(4)
                    })
                }
        }, LinearLayout.LayoutParams(-1, -2).apply {
            topMargin = activity.dp(6)
        })
        val dialog = activity.dialog("${credentials.user}@$alias").setView(fields)
            .setNegativeButton("Close", null).create()
        dialog.window?.setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE)
        dialog.setOnDismissListener {
            dismissed = true
            activity.sshDialogs.remove(dialog)
            connection?.close()
            sendKeys.shutdown()
        }
        activity.showDialog(dialog, secure = true)
        activity.sshDialogs.add(dialog)
        val listener = object : SSHObserver {
            override fun onOutput(data: ByteArray) {
                val copy = data.copyOf()
                activity.runOnUiThread {
                    if (!dismissed) {
                        val inputBytes = ByteBuffer.wrap(remainder + copy)
                        val decoded = CharBuffer.allocate(inputBytes.remaining())
                        decoder.decode(inputBytes, decoded, false)
                        remainder = ByteArray(inputBytes.remaining()).also { inputBytes.get(it) }
                        decoded.flip()
                        sessionOutput.append(decoded)
                        if (sessionOutput.length > 65_536) sessionOutput.delete(0, sessionOutput.length - 65_536)
                        transcript.text = ANSI.replace(sessionOutput, "").replace("\r\n", "\n")
                        scroll.post { scroll.fullScroll(View.FOCUS_DOWN) }
                    }
                }
            }
            override fun onClosed(message: String) {
                activity.runOnUiThread {
                    if (!dismissed) {
                        closed = true
                        status.text = message.ifEmpty { "Session closed" }
                        status.setTextColor(if (message.isEmpty()) activity.console.muted else activity.console.amber)
                        input.isEnabled = false
                    }
                }
            }
        }
        activity.submit(failure = {
            if (!dismissed) {
                dialog.dismiss()
                activity.error(it.message ?: "Could not start SSH")
            }
        }, discard = { result: Result<SSHConnection> -> result.getOrNull()?.close() }, action = { manager ->
            runCatching {
                if (credentials.savedKey != null) {
                    return@runCatching manager.openSSHWithSavedKey(
                        alias, credentials.user, credentials.client, credentials.savedKey, credentials.password,
                        fingerprint, listener,
                    )
                }
                val key = credentials.key?.let { activity.readDocument(it, 1 shl 20) } ?: byteArrayOf()
                manager.openSSH(
                    alias, credentials.user, credentials.client, credentials.password, credentials.passphrase,
                    fingerprint, key, listener,
                )
            }
        }) { result ->
            result.onSuccess { session ->
                if (dismissed || closed) session.close()
                else {
                    connection = session
                    status.text = "Connected"
                    status.setTextColor(activity.console.green)
                    input.isEnabled = true
                }
            }.onFailure {
                if (!dismissed) {
                    val message = it.message.orEmpty()
                    dialog.dismiss()
                    if (message.startsWith("SSH_HOST_KEY:")) {
                        val actual = message.removePrefix("SSH_HOST_KEY:")
                        val verification = activity.dialog("Verify SSH host key", warning = true)
                            .setMessage("Check this fingerprint against your server before trusting it.\n\n$actual")
                            .setNegativeButton("Cancel", null)
                            .setPositiveButton("Trust and connect") { _, _ -> connect(credentials, actual) }
                            .create()
                        activity.showDialog(verification, warning = true)
                    } else {
                        activity.error(message.ifEmpty { "Could not open SSH session" })
                    }
                }
            }
        }
    }

    private companion object {
        val ANSI = Regex("\\u001B(?:\\[[0-?]*[ -/]*[@-~]|\\][^\\u0007]*(?:\\u0007|\\u001B\\\\))")
    }
}
