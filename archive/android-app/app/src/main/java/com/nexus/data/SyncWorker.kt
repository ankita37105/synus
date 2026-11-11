package com.nexus.data

import android.content.Context
import androidx.work.BackoffPolicy
import androidx.work.Constraints
import androidx.work.CoroutineWorker
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.NetworkType
import androidx.work.PeriodicWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.WorkerParameters
import retrofit2.HttpException
import java.util.concurrent.TimeUnit

/**
 * Battery-friendly pull-based catch-up for when no WebSocket is live (app backgrounded,
 * doze, process death). Walks `GET /api/events?since=<last_seen_seq_id>` in pages until
 * it reaches `head`, applying each event through the same [SyncRepository] path the
 * socket uses — so the durable watermark and Room stay consistent regardless of path.
 *
 * This is the "optional one-shot sync (e.g. a background job on Android)" the API doc
 * describes, kept light: a single periodic worker, no polling loop, exponential backoff.
 */
class SyncWorker(
    appContext: Context,
    params: WorkerParameters,
) : CoroutineWorker(appContext, params) {

    override suspend fun doWork(): Result {
        val data = NexusData.get(applicationContext)
        if (!data.session.isSignedIn) return Result.success()

        return try {
            // Refresh the thread list so new conversations appear even offline-first.
            runCatching { data.repo.replaceThreads(data.api.threads().threads) }

            var since = data.repo.lastSeqId()
            // Page through the log; the hub returns ascending events and the new head.
            while (true) {
                val resp = data.api.events(since)
                if (resp.events.isEmpty()) break
                data.repo.applyRestEvents(resp)
                val newSince = maxOf(resp.head, data.repo.lastSeqId())
                if (newSince <= since) break
                since = newSince
                // A short page means we've reached the tail.
                if (resp.events.size < PAGE_HINT) break
            }
            Result.success()
        } catch (e: HttpException) {
            if (e.code() == 401) Result.success() else Result.retry()
        } catch (_: Exception) {
            Result.retry()
        }
    }

    companion object {
        private const val UNIQUE = "nexus-sync-catchup"
        private const val PAGE_HINT = 200

        /** Enqueue the periodic catch-up (idempotent). Call once after sign-in. */
        fun schedule(context: Context) {
            val constraints = Constraints.Builder()
                .setRequiredNetworkType(NetworkType.CONNECTED)
                .build()

            val request = PeriodicWorkRequestBuilder<SyncWorker>(15, TimeUnit.MINUTES)
                .setConstraints(constraints)
                .setBackoffCriteria(BackoffPolicy.EXPONENTIAL, 30, TimeUnit.SECONDS)
                .build()

            WorkManager.getInstance(context).enqueueUniquePeriodicWork(
                UNIQUE,
                ExistingPeriodicWorkPolicy.KEEP,
                request,
            )
        }

        fun cancel(context: Context) {
            WorkManager.getInstance(context).cancelUniqueWork(UNIQUE)
        }
    }
}
