package net.jordeu.kamacu.companion

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import androidx.core.content.edit
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

class Settings(context: Context) {
    private val prefs = context.getSharedPreferences("companion", Context.MODE_PRIVATE)
    val address get() = prefs.getString("origin", "").orEmpty()
    val serverVersion get() = prefs.getLong("server_version", 0L)
    val button: ButtonMapping get() {
        val saved = prefs.getString("mapping", null) ?: return ButtonMapping.PLAY_PAUSE
        return ButtonMapping.entries.firstOrNull { it.name == saved } ?: ButtonMapping.OFF
    }
    var inboxAlerts: Boolean
        get() = prefs.getBoolean("inbox_alerts", true)
        set(enabled) { prefs.edit { putBoolean("inbox_alerts", enabled) } }
    var keepScreenOn: Boolean
        get() = prefs.getBoolean("keep_screen_on", false)
        set(enabled) { prefs.edit { putBoolean("keep_screen_on", enabled) } }
    val autoMute get() = AutoMuteSettings(
        enabled = prefs.getBoolean("auto_mute", false),
        seconds = prefs.getInt("auto_mute_seconds", AutoMuteSettings.DEFAULT_SECONDS)
            .takeIf { it in AutoMuteSettings.RANGE } ?: AutoMuteSettings.DEFAULT_SECONDS,
    )
    val hasToken get() = prefs.contains("token")

    // A blank field preserves an existing token only for the exact saved origin.
    // The settings screen never reads the old secret back into an EditText.
    fun save(
        origin: String, token: String, forget: Boolean, button: ButtonMapping,
        alerts: Boolean = inboxAlerts, autoMute: AutoMuteSettings = this.autoMute,
    ): Boolean {
        val changed = origin != address || token.isNotEmpty() || forget
        prefs.edit {
            if (changed) putLong("server_version", serverVersion + 1)
            putBoolean("inbox_alerts", alerts)
            putBoolean("auto_mute", autoMute.enabled)
            putInt("auto_mute_seconds", autoMute.seconds)
            putString("origin", origin)
            putString("mapping", button.name)
            if (token.isNotEmpty()) {
                val cipher = Cipher.getInstance("AES/GCM/NoPadding")
                cipher.init(Cipher.ENCRYPT_MODE, key())
                cipher.updateAAD(origin.toByteArray())
                val sealed = cipher.iv + cipher.doFinal(token.toByteArray())
                putString("token", Base64.encodeToString(sealed, Base64.NO_WRAP))
            } else if (forget || address != origin) {
                remove("token")
            }
        }
        return changed
    }

    fun server(): Server? {
        val origin = address
        val token = prefs.getString("token", null)?.let {
            val sealed = Base64.decode(it, Base64.NO_WRAP)
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(128, sealed, 0, 12))
            cipher.updateAAD(origin.toByteArray())
            String(cipher.doFinal(sealed, 12, sealed.size - 12), Charsets.UTF_8)
        }
        return Server.parse(origin, token.orEmpty())
    }

    private fun key(): SecretKey {
        val alias = "kamacu.proxy"
        val store = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        (store.getKey(alias, null) as? SecretKey)?.let { return it }
        val generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore")
        generator.init(
            KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .build()
        )
        return generator.generateKey()
    }
}
