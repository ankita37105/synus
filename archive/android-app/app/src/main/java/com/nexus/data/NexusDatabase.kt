package com.nexus.data

import android.content.Context
import androidx.room.Database
import androidx.room.Room
import androidx.room.RoomDatabase

/**
 * The local Room database: the on-device mirror of the user's vault. Deliberately
 * tiny (three tables) to stay light on a phone just as the backend stays light on a
 * single VPS. WAL is enabled by default by Room, matching the server's SQLite WAL.
 */
@Database(
    entities = [
        ThreadEntity::class,
        MessageEntity::class,
        MetaEntity::class,
    ],
    version = 1,
    exportSchema = false,
)
abstract class NexusDatabase : RoomDatabase() {
    abstract fun threadDao(): ThreadDao
    abstract fun messageDao(): MessageDao
    abstract fun metaDao(): MetaDao

    companion object {
        @Volatile
        private var instance: NexusDatabase? = null

        /** Process-wide singleton; the sync client and UI share one connection pool. */
        fun get(context: Context): NexusDatabase =
            instance ?: synchronized(this) {
                instance ?: build(context.applicationContext).also { instance = it }
            }

        private fun build(context: Context): NexusDatabase =
            Room.databaseBuilder(context, NexusDatabase::class.java, "nexus-vault.db")
                // Local cache is fully re-derivable by replaying the event log from
                // seq_id 0, so a schema bump can safely drop and rebuild it.
                .fallbackToDestructiveMigration()
                .build()
    }
}
