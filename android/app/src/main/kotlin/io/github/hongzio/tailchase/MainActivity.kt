package io.github.hongzio.tailchase

import android.Manifest
import android.app.Activity
import android.app.AlertDialog
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.drawable.ColorDrawable
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.provider.OpenableColumns
import android.provider.Settings
import android.text.Editable
import android.text.InputType
import android.text.TextWatcher
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.view.WindowInsets
import android.view.WindowManager
import android.widget.ArrayAdapter
import android.widget.Button
import android.widget.CheckBox
import android.widget.EditText
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.PopupMenu
import android.widget.ScrollView
import android.widget.Spinner
import android.widget.TextView
import android.widget.Toast
import java.io.File
import java.util.Locale
import java.util.concurrent.Executors
import mobile.Manager
import mobile.Mobile
import org.json.JSONArray
import org.json.JSONObject

class MainActivity : Activity() {
    private enum class Tab(val label: String, val key: String) {
        SERVICES("Services", "services"), ALIAS("Alias", "remotes"), KEYS("Keys", "keys"),
    }

    private val worker = Executors.newSingleThreadExecutor()
    private val main = Handler(Looper.getMainLooper())
    internal val console by lazy { ConsoleStyle(this) }
    private val documents by lazy { TailcatDocuments(applicationContext) }
    private var state = JSONObject()
    private var lastSnapshot: String? = null
    private var tab = Tab.SERVICES
    private lateinit var query: EditText
    private lateinit var daemon: Button
    private lateinit var daemonState: TextView
    private lateinit var daemonLamp: View
    private lateinit var resultCount: TextView
    private lateinit var rows: LinearLayout
    private lateinit var tabButtons: Map<Tab, Button>
    private var active = false
    private var refreshPending = false
    internal val sshDialogs = mutableSetOf<AlertDialog>()
    private var pendingDocument: ((Uri) -> Unit)? = null
    private var sync: SyncFlow? = null
    private val poll = object : Runnable {
        override fun run() {
            if (active) {
                refresh()
                main.postDelayed(this, 1000)
            }
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        tab = Tab.entries.firstOrNull { it.name == savedInstanceState?.getString("tab") } ?: Tab.SERVICES
        val screen = column().apply {
            setBackgroundColor(console.black)
            setPadding(dp(18), dp(14), dp(18), dp(14))
        }
        if (Build.VERSION.SDK_INT >= 35) {
            screen.setOnApplyWindowInsetsListener { view, insets ->
                val safe = insets.getInsets(WindowInsets.Type.systemBars() or WindowInsets.Type.displayCutout() or WindowInsets.Type.ime())
                view.setPadding(safe.left + dp(18), safe.top + dp(14), safe.right + dp(18), safe.bottom + dp(14))
                insets
            }
        }
        val header = row().apply { gravity = Gravity.CENTER_VERTICAL }
        header.addView(ImageView(this).apply {
            setImageResource(R.drawable.ic_console_prompt)
            background = console.frame(outline = console.cyan)
            setPadding(dp(8), dp(8), dp(8), dp(8))
            importantForAccessibility = View.IMPORTANT_FOR_ACCESSIBILITY_NO
        }, LinearLayout.LayoutParams(dp(38), dp(38)).apply { marginEnd = dp(12) })
        header.addView(label(getString(R.string.app_name).uppercase(Locale.ROOT), 24f, strong = true).apply {
            letterSpacing = 0.08f
            gravity = Gravity.CENTER_VERTICAL
            maxLines = 1
            setAutoSizeTextTypeUniformWithConfiguration(16, 24, 1, android.util.TypedValue.COMPLEX_UNIT_SP)
            if (Build.VERSION.SDK_INT >= 28) isAccessibilityHeading = true
        }, LinearLayout.LayoutParams(0, dp(40), 1f).apply { marginEnd = dp(8) })
        header.addView(button("Menu") { showMenu(it) })
        screen.addView(header)

        val tabs = row()
        tabButtons = Tab.entries.associateWith { item ->
            button(item.label, ConsoleButton.TAB) {
                if (tab != item) {
                    tab = item
                    query.setText("")
                    render()
                }
            }.also {
                tabs.addView(it, LinearLayout.LayoutParams(0, -2, 1f))
            }
        }
        screen.addView(tabs, LinearLayout.LayoutParams(-1, -2).apply {
            setMargins(-dp(4), dp(10), -dp(4), dp(10))
        })

        daemon = button("Start daemon", ConsoleButton.PRIMARY) {
            if (state.optBoolean("running")) {
                stopService(DaemonService.intent(this))
            } else {
                startForegroundService(DaemonService.intent(this))
                if (Build.VERSION.SDK_INT >= 33 &&
                    checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
                ) {
                    val settings = getSharedPreferences("ui", MODE_PRIVATE)
                    if (!settings.getBoolean("askedNotifications", false)) {
                        settings.edit().putBoolean("askedNotifications", true).apply()
                        requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), 2)
                    }
                }
            }
            refresh()
        }
        val daemonPanel = row().apply {
            gravity = Gravity.CENTER_VERTICAL
            background = console.frame()
            setPadding(dp(12), dp(8), dp(6), dp(8))
        }
        val daemonStatus = column()
        daemonStatus.addView(label("DAEMON", 11f, console.cyan).apply { letterSpacing = 0.12f })
        val daemonStatusLine = row().apply { gravity = Gravity.CENTER_VERTICAL }
        daemonLamp = View(this).apply { importantForAccessibility = View.IMPORTANT_FOR_ACCESSIBILITY_NO }
        daemonStatusLine.addView(daemonLamp, LinearLayout.LayoutParams(dp(6), dp(6)).apply { marginEnd = dp(8) })
        daemonState = label("", 13f, strong = true)
        daemonStatusLine.addView(daemonState)
        daemonStatus.addView(daemonStatusLine, LinearLayout.LayoutParams(-1, -2).apply { topMargin = dp(5) })
        daemonPanel.addView(daemonStatus, LinearLayout.LayoutParams(0, -2, 1f))
        daemonPanel.addView(daemon, LinearLayout.LayoutParams(-2, -2))
        screen.addView(daemonPanel)

        val tools = row().apply { gravity = Gravity.CENTER_VERTICAL }
        query = EditText(this).apply {
            isSingleLine = true
            console.input(this)
            addTextChangedListener(object : TextWatcher {
                override fun beforeTextChanged(s: CharSequence?, start: Int, count: Int, after: Int) = Unit
                override fun onTextChanged(s: CharSequence?, start: Int, before: Int, count: Int) = render()
                override fun afterTextChanged(s: Editable?) = Unit
            })
        }
        tools.addView(query, LinearLayout.LayoutParams(0, -2, 1f).apply { marginEnd = dp(4) })
        tools.addView(button("Add", ConsoleButton.PRIMARY) { addEntry() })
        screen.addView(tools, LinearLayout.LayoutParams(-1, -2).apply {
            topMargin = dp(12)
            bottomMargin = dp(12)
            marginEnd = -dp(4)
        })

        val listings = column().apply { background = console.frame() }
        resultCount = label("", 11f, console.cyan).apply {
            letterSpacing = 0.10f
            setPadding(dp(12), dp(11), dp(12), dp(11))
        }
        listings.addView(resultCount)
        listings.addView(View(this).apply { setBackgroundColor(console.border) }, LinearLayout.LayoutParams(-1, 1))
        rows = column()
        listings.addView(ScrollView(this).apply {
            addView(rows)
            isFillViewport = true
            setPadding(1, 0, 1, 1)
        }, LinearLayout.LayoutParams(-1, 0, 1f))
        screen.addView(listings, LinearLayout.LayoutParams(-1, 0, 1f))
        screen.isFocusableInTouchMode = true
        setContentView(screen)
        screen.requestFocus()
        render()
    }

    override fun onSaveInstanceState(outState: Bundle) {
        outState.putString("tab", tab.name)
        super.onSaveInstanceState(outState)
    }

    override fun onStart() {
        super.onStart()
        active = true
        if (documents.linked() != null) {
            submit(action = { documents.sync() }, success = { refresh() })
        }
        main.post(poll)
    }

    override fun onStop() {
        active = false
        main.removeCallbacks(poll)
        super.onStop()
    }

    override fun onDestroy() {
        sshDialogs.toList().forEach { it.dismiss() }
        worker.shutdown()
        super.onDestroy()
    }

    private fun refresh() {
        if (refreshPending) return
        refreshPending = true
        submit(failure = {
            refreshPending = false
            daemon.contentDescription = it.message
        }, action = { it.snapshot() }) { snapshot ->
            refreshPending = false
            if (snapshot != lastSnapshot) {
                lastSnapshot = snapshot
                state = JSONObject(snapshot)
                render()
            }
        }
    }

    private fun render() {
        tabButtons.forEach { (item, action) -> action.isSelected = item == tab }
        val running = state.optBoolean("running")
        val signal = if (running) console.green else console.amber
        daemon.text = if (running) "Stop daemon" else "Start daemon"
        daemonState.text = if (running) "RUNNING" else "STOPPED"
        daemonState.setTextColor(signal)
        daemonLamp.setBackgroundColor(signal)
        query.hint = when (tab) {
            Tab.SERVICES -> "Search services"
            Tab.ALIAS -> "Search aliases"
            Tab.KEYS -> "Search keys"
        }
        rows.removeAllViews()
        val search = query.text.toString().trim()
        val entries = objectAt(tab.key)
        val ids = entries.keys().asSequence().sorted().filter { name ->
            name.contains(search, true) || entries.getJSONObject(name).toString().contains(search, true)
        }.toList()
        resultCount.text = when (tab) {
            Tab.SERVICES -> if (ids.size == 1) "1 SERVICE" else "${ids.size} SERVICES"
            Tab.ALIAS -> if (ids.size == 1) "1 ALIAS" else "${ids.size} ALIASES"
            Tab.KEYS -> if (ids.size == 1) "1 KEY" else "${ids.size} KEYS"
        }
        if (ids.isEmpty()) {
            val message = if (search.isNotEmpty()) "No matches" else when (tab) {
                Tab.SERVICES -> "No services yet"
                Tab.ALIAS -> "No aliases yet"
                Tab.KEYS -> "No keys yet"
            }
            rows.addView(label(message, 13f, console.muted).apply {
                gravity = Gravity.CENTER
                setPadding(dp(12), dp(26), dp(12), dp(26))
            }, LinearLayout.LayoutParams(-1, -1))
        }
        for (name in ids) {
            val entry = entries.getJSONObject(name)
            val description = when (tab) {
                Tab.ALIAS -> entry.optString("type")
                Tab.KEYS -> "${entry.optString("role")} · ${entry.optString("public").take(20)}…"
                Tab.SERVICES -> serviceSummary(name, entry)
            }
            val metadataColor = if (tab == Tab.SERVICES &&
                objectAt("runtime").optJSONObject(name)?.optString("state") in setOf("blocked", "retrying")
            ) console.amber else console.cyan
            rows.addView(column().apply {
                background = console.selectable()
                setPadding(dp(12), dp(12), dp(12), dp(12))
                addView(label(name, 14f, strong = true))
                addView(label(description, 12f, metadataColor), LinearLayout.LayoutParams(-1, -2).apply { topMargin = dp(5) })
                isFocusable = true
                setOnClickListener {
                    when (tab) {
                        Tab.ALIAS -> aliasActions(name, entry)
                        Tab.KEYS -> showKeyActions(name)
                        Tab.SERVICES -> serviceActions(name, entry)
                    }
                }
            }, LinearLayout.LayoutParams(-1, -2).apply { setMargins(dp(6), dp(6), dp(6), 0) })
        }
    }

    private fun serviceSummary(name: String, entry: JSONObject): String {
        val desired = if (entry.optBoolean("enabled")) "Enabled" else "Disabled"
        val runtime = objectAt("runtime").optJSONObject(name)?.optString("state") ?: "stopped"
        return "${entry.optString("kind")} · $desired · $runtime"
    }

    private fun addEntry() {
        when (tab) {
            Tab.ALIAS -> aliasForm()
            Tab.KEYS -> choose("Add key", listOf("Tailcat identity", "Generate SSH key")) {
                if (it == 0) keyForm() else sshKeyForm()
            }
            Tab.SERVICES -> choose("Add service", listOf("Forward", "Serve")) { serviceForm(it == 1) }
        }
    }

    private fun aliasForm(old: String? = null, entry: JSONObject = JSONObject()) {
        val form = form()
        val name = form.input("Name", old.orEmpty())
        val type = form.select("Type", listOf("tc", "nodekey", "ssh-public-key"), entry.optString("type"))
        val value = form.input("Value", entry.optString("value", entry.optString("address")))
        form.show(if (old == null) "Add alias" else "Edit alias", "Save") {
            val args = if (old == null) listOf("alias", "add", name.value())
                       else listOf("alias", "set", old, "--name=${name.value()}")
            execute(*(args + listOf("--type=${type.selectedItem}", "--value=${value.value()}")).toTypedArray())
        }
    }

    private fun aliasActions(name: String, entry: JSONObject) {
        val value = entry.optString("value", entry.optString("address"))
        val actions = mutableListOf(
            "Details" to { showInformation(name, "${entry.optString("type")}\n$value", value, sensitive = entry.optString("type") == "tc") },
            "Edit" to { aliasForm(name, entry) },
            "Delete" to { confirmDelete(name) { execute("alias", "delete", name) } },
        )
        if (entry.optString("type") == "tc") actions.add(1, "Open SSH" to {
            SshConsole(this, name, keyNames("client"), keyNames("ssh")).open()
        })
        chooseActions(name, actions)
    }

    private fun keyForm() {
        val form = form()
        val name = form.input("Key name")
        val role = form.select("Role", listOf("client", "server"))
        val method = form.select("Method", listOf("Generate", "Import private JSON"))
        form.show("Add identity", "Continue") {
            val id = name.value()
            val kind = role.selectedItem.toString()
            if (method.selectedItemPosition == 0) {
                if (kind == "server") regionForm(id, "auto", "Generate") { region -> change { it.generateKey(id, kind, region) } }
                else change { it.generateKey(id, kind, "") }
            } else openDocument { uri -> change { it.importKey(id, kind, readDocument(uri, 1 shl 20)) } }
        }
    }

    // Without the relay list, automatic selection and the current relay stay available.
    private fun regionForm(name: String, current: String, positive: String, save: (String) -> Unit) {
        val show = { labels: List<String>, title: String ->
            val listed = listOf("auto") + labels
            val choices = if (listed.any { it.substringBefore(' ') == current }) listed else listed + current
            val form = form()
            val region = form.select(title, choices, choices.first { it.substringBefore(' ') == current })
            form.show("Relay region: $name", positive) { save(region.selectedItem.toString().substringBefore(' ')) }
        }
        submit(
            failure = { show(emptyList(), "Region (list unavailable; reopen to retry)") },
            action = { JSONArray(it.regions()).strings() },
        ) { show(it, "Region") }
    }

    private fun sshKeyForm() {
        val form = form()
        val name = form.input("Key name")
        form.show("Generate Ed25519 SSH key", "Generate") {
            change { it.generateKey(name.value(), "ssh", "") }
        }
    }

    private fun showKeyActions(name: String) {
        val key = objectAt("keys").optJSONObject(name)
        if (key?.optString("role") != "ssh") {
            keyActions(name)
            return
        }
        val public = key.optString("public")
        chooseActions(name, listOf(
            "Public key" to { showInformation(name, public, public) },
            "Save public key as alias" to {
                val form = form()
                val alias = form.input("Alias name", name)
                form.show("Save SSH public key as alias", "Save") {
                    execute("key", "save-alias", name, "--name=${alias.value()}")
                }
            },
            "Delete" to { confirmDelete(name) { execute("key", "delete", name) } },
        ))
    }

    private fun editRegion(name: String) = execute("key", "show", name) { output ->
        regionForm(name, JSONObject(output).optString("region").ifEmpty { "auto" }, "Save") { region ->
            execute("key", "set-region", name, "--region=$region") { message ->
                showInformation("Relay region", message.trim())
                refresh()
            }
        }
    }

    private fun keyActions(name: String) = chooseActions(name, listOf<Pair<String, () -> Unit>>(
        "Public details and saved address" to {
            execute("key", "show", name) { output ->
                val details = JSONObject(output)
                val address = details.optString("address")
                val publicKey = details.optString("public")
                val actions = mutableListOf("Public key" to { showInformation(name, publicKey, publicKey) })
                if (address.isNotEmpty()) actions.add(
                    "Saved TC address" to {
                        showInformation(name, listOf(address, details.optString("address_note")).filter { it.isNotEmpty() }.joinToString("\n\n"), address, true)
                    },
                )
                actions.add("Metadata" to { showInformation(name, details.toString(2), null, true) })
                chooseActions(name, actions)
            }
        },
        "Reveal private identity" to {
            val confirmation = dialog("Reveal private key?", warning = true)
                .setMessage("Anyone with this private key can use this Tailcat identity.")
                .setNegativeButton("Cancel", null).setPositiveButton("Reveal") { _, _ ->
                    execute("key", "show", name, "--private=true") { output ->
                        val private = JSONObject(output).optJSONObject("private")?.toString(2).orEmpty()
                        showInformation(name, private, null, true)
                    }
                }.create()
            showDialog(confirmation, warning = true)
        },
        "Relay region" to { editRegion(name) },
        "Delete" to { confirmDelete(name) { execute("key", "delete", name) } },
    ).filter {
        val key = objectAt("keys").optJSONObject(name)
        val managed = key?.optString("source") != "tailcat"
        when (it.first) {
            "Delete" -> managed
            "Relay region" -> managed && key?.optString("role") == "server"
            else -> true
        }
    })

    private fun serviceForm(serve: Boolean) {
        val form = form()
        val name = form.input("Service name")
        val destinations = if (serve) keyNames("server") else aliasNames("tc")
        if (destinations.isEmpty()) {
            error(if (serve) "Create or import a server key first." else "Add a TC address alias first.")
            return
        }
        val destination = form.select(if (serve) "Server identity" else "TC address alias", destinations)
        val ports = form.input(if (serve) "Ports, ranges or all, exit-node, ssh, files" else "Ports or mappings, e.g. 8080:80")
        val bind = if (serve) null else form.input("Local bind address", "127.0.0.1")
        val client = if (serve) null else form.select("Client identity", listOf("Ephemeral") + keyNames("client"))
        val anyone = if (serve) form.check("Allow anyone with the TC address") else null
        val allowed = if (serve) aliasNames("nodekey").associateWith { form.check("Allow $it") } else emptyMap()
        val savedSSHKeys = if (serve) sshKeyChecks(form) else emptyMap()
        val auth = if (serve) sshSourcesInput(form) else null
        form.show(if (serve) "Add serve service" else "Add forward service", "Save") {
            val args = mutableListOf("service", "add", name.value(), "--ports=${ports.value()}")
            if (serve) {
                val isPublic = anyone?.isChecked == true
                args += listOf(
                    "--kind=serve", "--server-key=${destination.selectedItem}", "--allow-anyone=$isPublic",
                    "--allow=${if (isPublic) "" else allowed.filterValues { it.isChecked }.keys.joinToString(",")}",
                    "--ssh-key-refs=${savedSSHKeys.filterValues { it.isChecked }.keys.joinToString(",")}",
                    "--ssh-authorized-keys=${auth?.value().orEmpty()}",
                )
            } else {
                args += listOf("--kind=forward", "--remote=${destination.selectedItem}", "--bind=${bind?.value().orEmpty()}")
                if (client != null && client.selectedItemPosition > 0) args += "--client-key=${client.selectedItem}"
            }
            execute(*args.toTypedArray())
        }
    }

    private fun serviceActions(name: String, entry: JSONObject) {
        val runtime = objectAt("runtime").optJSONObject(name)
        val activeAddress = runtime?.optString("address").orEmpty()
        val details = buildString {
            append(serviceSummary(name, entry))
            append("\n\n")
            append(entry.toString(2))
            if (runtime != null) append("\n\n").append(runtime.toString(2))
        }
        val actions = mutableListOf(
            "Details" to { showInformation(name, details, activeAddress.ifEmpty { null }, true) },
            (if (entry.optBoolean("enabled")) "Disable" else "Enable") to {
                execute(if (entry.optBoolean("enabled")) "disable" else "enable", name)
            },
        )
        if (activeAddress.isNotEmpty()) actions.add(
            1, "Copy running TC address" to { copy("Tailcat address", activeAddress, true) },
        )
        if (entry.optString("kind") == "serve") actions.add("Allowed clients" to { allowForm(name, entry) })
        val ports = entry.optJSONArray("ports").strings()
        if (entry.optString("kind") == "serve" && ports.any { it == "ssh" || it == "files" }) {
            actions.add("SSH authorized keys" to { sshKeysForm(name, entry) })
        }
        if (ports.contains("files")) actions.add(
            "Add file to served folder" to { openDocument { uri -> shareFile(name, uri) } },
        )
        actions.add("Delete" to { confirmDelete("service $name") { change { it.deleteService(name) } } })
        chooseActions(name, actions)
    }

    private fun sshKeyChecks(form: Form, selected: List<String> = emptyList()): Map<String, CheckBox> = buildMap {
        for (name in keyNames("ssh")) {
            val ref = "key:$name"
            put(ref, form.check("Authorize saved SSH key $name", ref in selected))
        }
        for (name in aliasNames("ssh-public-key")) {
            val ref = "alias:$name"
            put(ref, form.check("Authorize SSH public alias $name", ref in selected))
        }
    }

    private fun sshSourcesInput(form: Form, value: String = ""): EditText {
        val auth = form.input("SSH authorized keys or username@github", value)
        form.button("Read authorized keys from file") {
            openDocument { uri -> submit(action = { readDocument(uri, 1 shl 20).decodeToString() }) { auth.setText(it) } }
        }
        return auth
    }

    private fun sshKeysForm(name: String, entry: JSONObject) {
        val form = form()
        val checks = sshKeyChecks(form, entry.optJSONArray("ssh_key_refs").strings())
        val auth = sshSourcesInput(form, entry.optString("ssh_authorized_keys"))
        form.show("SSH authorized keys", "Save") {
            val selected = checks.filterValues { it.isChecked }.keys.joinToString(",")
            execute("service", "ssh-keys", name, "--ssh-key-refs=$selected", "--ssh-authorized-keys=${auth.value()}")
        }
    }

    private fun allowForm(name: String, entry: JSONObject) {
        val form = form()
        val anyone = form.check("Allow anyone with the TC address", entry.optBoolean("allow_anyone"))
        val saved = entry.optJSONArray("allow").strings()
        val choices = (aliasNames("nodekey") + saved).distinct().associateWith { form.check(it, it in saved) }
        form.show("Allowed clients", "Save") {
            val selected = if (anyone.isChecked) emptyList() else choices.filterValues { it.isChecked }.keys.toList()
            execute(*(listOf("allow", name, "--anyone=${anyone.isChecked}") + selected).toTypedArray())
        }
    }

    private fun showMenu(anchor: View) = PopupMenu(this, anchor, Gravity.END).apply {
        menu.add("Daemon status").setOnMenuItemClickListener {
            val text = buildString {
                append(if (state.optBoolean("running")) "Daemon running" else "Daemon stopped")
                val runtime = objectAt("runtime")
                for (name in objectAt("services").keys()) {
                    append("\n").append(name).append(" · ").append(serviceSummary(name, objectAt("services").getJSONObject(name)))
                    val stateError = runtime.optJSONObject(name)?.optString("error").orEmpty()
                    if (stateError.isNotEmpty()) append("\n").append(stateError)
                }
                runtime.optJSONObject("")?.optString("error")?.let { append("\n").append(it) }
            }
            showInformation("Daemon status", text)
            true
        }
        val device = state.optString("device_name")
        menu.add(if (device.isEmpty()) "Set device name" else "Device name: $device").setOnMenuItemClickListener {
            deviceNameForm(device)
            true
        }
        menu.add("Sync with QR").setOnMenuItemClickListener { startSync { it.scan() }; true }
        menu.add("Enter sync code").setOnMenuItemClickListener { startSync { it.enterCode() }; true }
        menu.add("Import encrypted aliases").setOnMenuItemClickListener { openDocument(::importBundle); true }
        menu.add("Export encrypted aliases").setOnMenuItemClickListener { exportBundle(); true }
        menu.add("Link Tailcat key folder").setOnMenuItemClickListener {
            chooseDocument(Intent(Intent.ACTION_OPEN_DOCUMENT_TREE).addFlags(
                Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_PERSISTABLE_URI_PERMISSION,
            )) { uri -> change { documents.link(uri) } }
            true
        }
        if (documents.linked() != null) {
            menu.add("Refresh linked keys").setOnMenuItemClickListener { change { documents.sync() }; true }
            menu.add("Disconnect key folder").setOnMenuItemClickListener { change { documents.unlink() }; true }
        }
        menu.add("Help").setOnMenuItemClickListener {
            showInformation("Help", "Alias stores TC addresses for forwarding and SSH, and nodekeys for access lists. Keys stores client and server identities. Services stores forwards and servers. Enable a service and start the daemon to run it. Use the Menu to name this device, to sync aliases with a computer by scanning the QR code from tailchase sync, and to transfer an encrypted alias bundle.")
            true
        }
        show()
    }

    // A sync names this device's keys for the computer, so it needs a device name.
    private fun startSync(begin: (SyncFlow) -> Unit) {
        if (sync != null) return
        val start = {
            val flow = SyncFlow(this) {
                sync = null
                refresh()
            }
            sync = flow
            begin(flow)
        }
        if (state.optString("device_name").isNotEmpty()) return start()
        val form = form()
        val name = form.input("Device name", suggestedDeviceName())
        form.show("Name this device before syncing", "Continue") {
            execute("device", "name", name.value()) {
                refresh()
                start()
            }
        }
    }

    private fun deviceNameForm(current: String) {
        val form = form()
        val name = form.input("Device name", current.ifEmpty { suggestedDeviceName() })
        form.show("Device name", "Save") { execute("device", "name", name.value()) }
    }

    private fun suggestedDeviceName(): String = Mobile.suggestDeviceName(
        Settings.Global.getString(contentResolver, Settings.Global.DEVICE_NAME).orEmpty(),
        Build.MODEL.orEmpty(),
    )

    private fun importBundle(uri: Uri) {
        val form = form()
        val password = form.password("Decryption password")
        val dryRun = form.check("Validate only")
        form.show("Import encrypted aliases", "Continue", secure = true) {
            val secret = password.text.toString()
            val preview = dryRun.isChecked
            submit(action = { it.importAliases(readDocument(uri, 16 shl 20), secret, preview) }) { summary ->
                showInformation(if (preview) "Import validated" else "Aliases imported", summary)
                refresh()
            }
        }
    }

    private fun exportBundle() {
        val form = form()
        val password = form.password("Encryption password")
        val confirmation = form.password("Confirm password")
        form.show("Export encrypted aliases", "Continue", secure = true) {
            val secret = password.text.toString()
            val repeated = confirmation.text.toString()
            submit(action = { it.exportAliases(secret, repeated) }) { data ->
                chooseDocument(Intent(Intent.ACTION_CREATE_DOCUMENT).setType("application/octet-stream")
                    .putExtra(Intent.EXTRA_TITLE, "aliases.tailchase")) { uri ->
                    change {
                        requireNotNull(contentResolver.openOutputStream(uri)) { "Could not open the output document" }
                            .use { it.write(data) }
                    }
                }
            }
        }
    }

    private fun shareFile(service: String, uri: Uri) = change {
        val name = requireNotNull(
            contentResolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { data ->
                if (data.moveToFirst()) data.getString(0) else null
            },
        ) { "The document has no file name" }
        require(name.isNotBlank() && name != "." && name != ".." && !name.contains('/') && !name.contains('\\')) {
            "Invalid document name"
        }
        val dir = File(Tailchase.directory(this), "shared/$service")
        require(dir.isDirectory || dir.mkdirs()) { "Could not create the served folder" }
        val dest = File(dir, name)
        val temp = File.createTempFile(".copy-", ".tmp", cacheDir)
        try {
            requireNotNull(contentResolver.openInputStream(uri)) { "Could not open the document" }.use { input ->
                temp.outputStream().use { output -> input.copyTo(output) }
            }
            java.nio.file.Files.move(temp.toPath(), dest.toPath())
        } finally {
            temp.delete()
        }
    }

    internal fun openDocument(result: (Uri) -> Unit) =
        chooseDocument(Intent(Intent.ACTION_OPEN_DOCUMENT).setType("*/*"), result)

    private fun chooseDocument(intent: Intent, result: (Uri) -> Unit) {
        pendingDocument = result
        try {
            if (intent.action != Intent.ACTION_OPEN_DOCUMENT_TREE) intent.addCategory(Intent.CATEGORY_OPENABLE)
            startActivityForResult(intent, 1)
        } catch (e: Exception) {
            pendingDocument = null
            error(e.message ?: "File picker unavailable")
        }
    }

    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode != 1) return
        val callback = pendingDocument
        pendingDocument = null
        if (resultCode == RESULT_OK) data?.data?.let { callback?.invoke(it) }
    }

    internal fun readDocument(uri: Uri, maxBytes: Int): ByteArray = readBoundedDocument(uri, maxBytes)

    private fun keyNames(role: String) = names("keys", "role", role)
    private fun aliasNames(type: String) = names("remotes", "type", type)
    private fun names(section: String, attribute: String, value: String): List<String> =
        objectAt(section).let { it.keys().asSequence().filter { name -> it.getJSONObject(name).optString(attribute) == value }.sorted().toList() }

    private fun objectAt(key: String): JSONObject = state.optJSONObject(key) ?: JSONObject()
    private fun JSONArray?.strings(): List<String> = if (this == null) emptyList() else List(length()) { optString(it) }

    private fun execute(vararg args: String, success: ((String) -> Unit)? = null) {
        submit(action = { it.execute(JSONArray(args.toList()).toString()) }) { result ->
            if (success != null) success(result) else completed()
        }
    }

    private fun change(action: (Manager) -> Unit) = submit(action = action) { completed() }

    private fun completed() {
        Toast.makeText(this, "Saved", Toast.LENGTH_SHORT).show()
        refresh()
    }

    internal fun <T> submit(
        failure: (Throwable) -> Unit = { error(it.message ?: "Operation failed") },
        discard: (T) -> Unit = {},
        action: (Manager) -> T,
        success: (T) -> Unit,
    ) {
        worker.execute {
            val result = runCatching { action(Tailchase.open(applicationContext)) }
            runOnUiThread {
                if (!isDestroyed) result.onSuccess(success).onFailure(failure)
                else result.onSuccess(discard)
            }
        }
    }

    private fun choose(title: String, choices: List<String>, select: (Int) -> Unit) {
        val adapter = object : ArrayAdapter<String>(this, android.R.layout.simple_list_item_1, choices) {
            override fun getView(position: Int, convertView: View?, parent: ViewGroup): View =
                (super.getView(position, convertView, parent) as TextView).apply { console.text(this, 14f) }
        }
        val options = dialog(title).setAdapter(adapter) { _, index -> select(index) }.create()
        showDialog(options)
        options.listView?.apply {
            divider = ColorDrawable(console.border)
            dividerHeight = 1
        }
    }

    private fun chooseActions(title: String, choices: List<Pair<String, () -> Unit>>) =
        choose(title, choices.map { it.first }) { choices[it].second() }

    private fun confirmDelete(name: String, action: () -> Unit) {
        val confirmation = dialog("Delete $name?", warning = true)
            .setNegativeButton("Cancel", null).setPositiveButton("Delete") { _, _ -> action() }.create()
        showDialog(confirmation, warning = true)
    }

    internal fun error(message: String) {
        val warning = dialog("Tailchase", warning = true).setMessage(message).setPositiveButton("OK", null).create()
        showDialog(warning, warning = true)
    }

    private fun showInformation(title: String, text: String, copyValue: String? = null, sensitive: Boolean = false) {
        val content = label(text).apply { setTextIsSelectable(true); setPadding(dp(22), dp(8), dp(22), dp(8)) }
        val dialog = dialog(title).setView(ScrollView(this).apply { addView(content) })
            .setPositiveButton("Close", null)
        if (copyValue != null) dialog.setNeutralButton("Copy") { _, _ -> copy(title, copyValue, sensitive) }
        showDialog(dialog.create(), secure = sensitive)
    }

    private fun copy(label: String, value: String, sensitive: Boolean) {
        val clip = ClipData.newPlainText(label, value)
        if (sensitive && Build.VERSION.SDK_INT >= 24) {
            clip.description.extras = android.os.PersistableBundle().apply { putBoolean("android.content.extra.IS_SENSITIVE", true) }
        }
        getSystemService(ClipboardManager::class.java).setPrimaryClip(clip)
    }

    internal fun dialog(title: String, warning: Boolean = false): AlertDialog.Builder =
        AlertDialog.Builder(this).setCustomTitle(
            label(title, 16f, if (warning) console.amber else console.green, strong = true).apply {
                setPadding(dp(20), dp(18), dp(20), dp(13))
                if (Build.VERSION.SDK_INT >= 28) isAccessibilityHeading = true
            },
        )

    internal fun showDialog(dialog: AlertDialog, secure: Boolean = false, warning: Boolean = false) {
        if (secure) dialog.window?.addFlags(WindowManager.LayoutParams.FLAG_SECURE)
        dialog.show()
        console.styleDialog(dialog, warning)
    }

    internal fun form() = Form(this)
    internal fun label(value: String, size: Float = 14f, color: Int = console.green, strong: Boolean = false) =
        TextView(this).apply {
            text = value
            console.text(this, size, color, strong)
        }

    internal fun column() = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
    internal fun row() = LinearLayout(this).apply { orientation = LinearLayout.HORIZONTAL; isBaselineAligned = false }
    internal fun button(title: String, variant: ConsoleButton = ConsoleButton.SECONDARY, compact: Boolean = false, action: (View) -> Unit) =
        Button(this).apply {
            text = title
            console.action(this, variant, compact)
            setOnClickListener(action)
        }

    internal fun dp(value: Int) = console.dp(value)
    private fun EditText.value() = text.toString().trim()
}

internal class Form(private val activity: MainActivity) {
    private val fields = activity.column().apply {
        setPadding(activity.dp(20), activity.dp(8), activity.dp(20), activity.dp(10))
    }

    fun input(title: String, value: String = ""): EditText = field(title, value, InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_MULTI_LINE)
    fun password(title: String): EditText = field(title, "", InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD)

    private fun field(title: String, value: String, type: Int): EditText = EditText(activity).apply {
        hint = title
        inputType = type
        setText(value)
        maxLines = 4
        importantForAutofill = View.IMPORTANT_FOR_AUTOFILL_NO
        activity.console.input(this)
        addToForm(this)
    }

    fun select(title: String, values: List<String>, selected: String = "") = Spinner(activity).apply {
        addToForm(activity.label(title, 12f, activity.console.cyan))
        adapter = object : ArrayAdapter<String>(activity, android.R.layout.simple_spinner_item, values) {
            init { setDropDownViewResource(android.R.layout.simple_spinner_dropdown_item) }

            override fun getView(position: Int, convertView: View?, parent: ViewGroup): View =
                style(super.getView(position, convertView, parent), activity.dp(32))

            override fun getDropDownView(position: Int, convertView: View?, parent: ViewGroup): View =
                style(super.getDropDownView(position, convertView, parent), activity.dp(12))

            private fun style(view: View, end: Int): View = (view as TextView).apply {
                activity.console.text(this, 13f)
                gravity = Gravity.CENTER_VERTICAL
                setPadding(activity.dp(12), activity.dp(9), end, activity.dp(9))
            }
        }
        contentDescription = title
        setSelection(values.indexOf(selected).coerceAtLeast(0))
        activity.console.spinner(this)
        addToForm(this, gap = 5)
    }

    fun check(title: String, checked: Boolean = false) = CheckBox(activity).apply {
        text = title
        isChecked = checked
        activity.console.check(this)
        addToForm(this)
    }

    fun button(title: String, action: () -> Unit) {
        addToForm(activity.button(title) { action() })
    }

    private fun addToForm(view: View, gap: Int = 8) {
        fields.addView(view, LinearLayout.LayoutParams(-1, -2).apply {
            if (fields.childCount > 0) topMargin = activity.dp(gap)
        })
    }

    fun show(title: String, positive: String, secure: Boolean = false, action: () -> Unit) {
        val dialog = activity.dialog(title).setView(ScrollView(activity).apply { addView(fields) })
            .setNegativeButton("Cancel", null).setPositiveButton(positive) { _, _ -> action() }.create()
        activity.showDialog(dialog, secure = secure)
    }
}
