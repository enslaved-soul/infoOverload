package com.infooverload.android.internal

import java.util.concurrent.Executor
import java.util.concurrent.ExecutorService
import java.util.concurrent.Executors
import java.util.concurrent.ScheduledThreadPoolExecutor
import java.util.concurrent.ThreadFactory
import java.util.concurrent.TimeUnit

private fun daemonFactory(name: String, onThread: (Thread) -> Unit = {}) = ThreadFactory { r ->
    Thread(r, name).apply {
        isDaemon = true
        priority = Thread.NORM_PRIORITY - 1
        onThread(this)
    }
}

/** One background thread that owns the SDK's state and timers. */
internal class ExecutorScheduler : Scheduler {
    @Volatile private var thread: Thread? = null
    private val executor = ScheduledThreadPoolExecutor(1, daemonFactory("infooverload") { thread = it }).apply {
        removeOnCancelPolicy = true
    }

    override fun execute(task: Runnable) = executor.execute(task)

    override fun schedule(delayMs: Long, task: Runnable): Cancellable {
        val f = executor.schedule(task, delayMs.coerceAtLeast(0L), TimeUnit.MILLISECONDS)
        return Cancellable { f.cancel(false) }
    }

    override fun isSchedulerThread(): Boolean = Thread.currentThread() === thread
}

/** The thread blocking HTTP calls run on, so the state thread never waits on the network. */
internal fun networkExecutor(): Executor {
    val ex: ExecutorService = Executors.newSingleThreadExecutor(daemonFactory("infooverload-net"))
    // An exception escaping a plain executor thread would reach the app's uncaught-exception handler and crash it.
    return Executor { task ->
        ex.execute {
            try {
                task.run()
            } catch (t: Throwable) {
                // not expected: transport and probe failures are caught where they happen
            }
        }
    }
}

internal object WallClock : Clock {
    override fun nowMs(): Long = System.currentTimeMillis()
}
