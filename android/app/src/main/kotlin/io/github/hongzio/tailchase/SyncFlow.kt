package io.github.hongzio.tailchase

import android.app.AlertDialog
import android.view.View
import android.widget.LinearLayout
import android.widget.RadioButton
import android.widget.RadioGroup
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import com.google.mlkit.common.MlKitException
import com.google.mlkit.vision.barcode.common.Barcode
import com.google.mlkit.vision.codescanner.GmsBarcodeScannerOptions
import com.google.mlkit.vision.codescanner.GmsBarcodeScanning
import java.util.concurrent.Executors
import mobile.SyncSession
import org.json.JSONArray
import org.json.JSONObject

/**
 * Joins a sync hosted by a computer. Network calls run on their own thread:
 * applying waits for the user at the computer, which must not hold up the
 * activity's worker.
 */
internal class SyncFlow(private val activity: MainActivity, private val done: () -> Unit) {
    private val jobs = Executors.newSingleThreadExecutor()
    private var session: SyncSession? = null
    private var ended = false

    fun scan() {
        // Play services can take a while to start the scanner, for example
        // while it downloads or updates the module. Show progress until the
        // scan ends; the scanner covers this dialog once it opens.
        val opening = activity.dialog("Opening the code scanner")
            .setMessage("Google Play services is starting the camera. The first time, it may download the scanner.")
            .setCancelable(false)
            .setNegativeButton("Cancel") { _, _ -> end(cancel = false) }
            .create()
        activity.showDialog(opening)
        val options = GmsBarcodeScannerOptions.Builder()
            .setBarcodeFormats(Barcode.FORMAT_QR_CODE)
            .enableAutoZoom()
            .build()
        GmsBarcodeScanning.getClient(activity, options).startScan()
            .addOnCompleteListener { if (opening.isShowing && !activity.isDestroyed) opening.dismiss() }
            .addOnSuccessListener { barcode ->
                if (ended) return@addOnSuccessListener
                val code = barcode.rawValue
                if (code.isNullOrEmpty()) fail("The QR code contains no text.") else connect(code)
            }
            .addOnCanceledListener { end(cancel = false) }
            .addOnFailureListener {
                if (ended) return@addOnFailureListener
                // Closing the scanner can arrive as a failure. Back returns INTERNAL
                // on some Play services versions, so that one gets a hint, not an error.
                when ((it as? MlKitException)?.errorCode) {
                    MlKitException.CODE_SCANNER_CANCELLED, MlKitException.CANCELLED -> end(cancel = false)
                    MlKitException.INTERNAL -> {
                        end(cancel = false)
                        Toast.makeText(activity, "No QR code was scanned", Toast.LENGTH_SHORT).show()
                    }
                    MlKitException.CODE_SCANNER_UNAVAILABLE ->
                        fail("The Google code scanner is still downloading or unavailable. Try again shortly, or use Enter sync code.")
                    MlKitException.CODE_SCANNER_TASK_IN_PROGRESS ->
                        fail("The code scanner is still starting from an earlier attempt. Try again in a moment.")
                    else -> fail(it.message ?: "Could not open the code scanner. Use Enter sync code instead.")
                }
            }
    }

    fun enterCode() {
        val form = activity.form()
        val code = form.input("Sync code shown on the computer")
        form.show("Enter sync code", "Connect", secure = true) { connect(code.text.toString().trim()) }
    }

    private fun connect(code: String) {
        var cancelled = false
        val progress = activity.dialog("Connecting")
            .setMessage("Reaching the computer over Tailcat…")
            .setCancelable(false)
            .setNegativeButton("Cancel") { _, _ ->
                cancelled = true
                end(cancel = true)
            }
            .create()
        activity.showDialog(progress)
        background({ Tailchase.open(activity.applicationContext).startSync(code) }, { started ->
            if (cancelled || ended) {
                Thread { started.cancel() }.start()
                return@background
            }
            progress.dismiss()
            session = started
            review(mutableMapOf())
        }) {
            progress.dismiss()
            if (!cancelled) fail(it.message ?: "Could not connect to the computer.")
        }
    }

    private fun review(choices: MutableMap<String, String>) {
        val current = session ?: return
        var plan = JSONObject(current.plan(JSONObject(choices.toMap()).toString()))
        val peer = plan.getString("peer_device")
        val local = plan.getString("local_device")
        val content = activity.column().apply { setPadding(activity.dp(20), activity.dp(4), activity.dp(20), activity.dp(10)) }
        fun heading(text: String) = activity.label(text, 12f, activity.console.cyan).apply {
            setPadding(0, activity.dp(12), 0, activity.dp(4))
        }
        val localChanges = activity.label("")
        val peerChanges = activity.label("")
        fun showChanges() {
            localChanges.text = changes(plan.getJSONArray("local_changes"))
            peerChanges.text = changes(plan.getJSONArray("peer_changes"))
        }
        showChanges()
        content.addView(heading("ON THIS DEVICE ($local)"))
        content.addView(localChanges)
        content.addView(heading("ON $peer"))
        content.addView(peerChanges)
        val notes = plan.getJSONArray("notes")
        for (i in 0 until notes.length()) {
            content.addView(activity.label(notes.getString(i), 12f, activity.console.amber).apply {
                setPadding(0, activity.dp(8), 0, 0)
            })
        }
        val conflicts = plan.getJSONArray("conflicts")
        if (conflicts.length() > 0) content.addView(heading("CONFLICTS · CHOOSE ONE EACH"))
        for (i in 0 until conflicts.length()) {
            val conflict = conflicts.getJSONObject(i)
            val id = conflict.getString("id")
            content.addView(activity.label(conflict.getString("title"), 14f, activity.console.amber, strong = true).apply {
                setPadding(0, activity.dp(10), 0, activity.dp(4))
            })
            val details = conflict.getJSONArray("details")
            for (d in 0 until details.length()) {
                content.addView(activity.label(details.getString(d), 12f, activity.console.muted).apply { setTextIsSelectable(true) })
            }
            val group = RadioGroup(activity)
            val options = conflict.getJSONArray("options")
            for (o in 0 until options.length()) {
                val option = options.getJSONObject(o)
                group.addView(RadioButton(activity).apply {
                    this.id = View.generateViewId()
                    text = option.getString("label")
                    activity.console.check(this)
                    isChecked = choices[id] == option.getString("id")
                    setOnCheckedChangeListener { _, checked ->
                        if (checked) {
                            choices[id] = option.getString("id")
                            plan = JSONObject(current.plan(JSONObject(choices.toMap()).toString()))
                            showChanges()
                        }
                    }
                })
            }
            content.addView(group)
        }
        val dialog = activity.dialog("Sync with $peer")
            .setView(ScrollView(activity).apply { addView(content) })
            .setCancelable(false)
            .setNegativeButton("Cancel") { _, _ -> end(cancel = true) }
            .setPositiveButton("Apply", null)
            .create()
        activity.showDialog(dialog)
        // Keep the dialog open until every conflict has a choice.
        dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener {
            if (plan.getInt("unresolved") > 0) {
                Toast.makeText(activity, "Choose an option for every conflict", Toast.LENGTH_SHORT).show()
            } else {
                dialog.dismiss()
                apply(choices.toMap(), peer)
            }
        }
    }

    private fun changes(list: JSONArray): String =
        if (list.length() == 0) "No changes" else (0 until list.length()).joinToString("\n") { "• " + list.getString(it) }

    private fun apply(choices: Map<String, String>, peer: String) {
        val current = session ?: return
        val waiting = activity.dialog("Waiting for $peer")
            .setMessage("Accept the changes on $peer. This device updates after it does.")
            .setCancelable(false)
            .setNegativeButton("Cancel") { _, _ -> end(cancel = true) }
            .create()
        activity.showDialog(waiting)
        background({ current.apply(JSONObject(choices).toString()) }, { summary ->
            waiting.dismiss()
            end(cancel = false)
            activity.showDialog(activity.dialog("Sync complete").setMessage(summary).setPositiveButton("Close", null).create())
        }) {
            waiting.dismiss()
            if (!ended) {
                end(cancel = false)
                activity.error(it.message ?: "Sync failed.")
            }
        }
    }

    private fun fail(message: String) {
        end(cancel = false)
        activity.error(message)
    }

    // Closing runs on its own thread: it must interrupt an apply that is
    // still waiting on the jobs thread.
    private fun end(cancel: Boolean) {
        if (ended) return
        ended = true
        val current = session
        session = null
        if (current != null) Thread { if (cancel) current.cancel() else current.close() }.start()
        jobs.shutdown()
        done()
    }

    private fun <T> background(action: () -> T, success: (T) -> Unit, failure: (Throwable) -> Unit) {
        jobs.execute {
            val result = runCatching(action)
            activity.runOnUiThread {
                if (activity.isDestroyed) result.onSuccess { (it as? SyncSession)?.cancel() }
                else result.onSuccess(success).onFailure(failure)
            }
        }
    }
}
