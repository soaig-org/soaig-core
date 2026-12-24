use std::{
    io,
    os::unix::process::parent_id,
    process,
    sync::{
        Arc,
        atomic::{AtomicU64, Ordering::SeqCst},
    },
    thread::{self, Thread},
    time::{Duration, SystemTime, UNIX_EPOCH},
};

use rustix::process::{DumpableBehavior, set_dumpable_behavior};

/// Status of a process that ran out of time.
const TOO_LATE: i32 = 3;

/// How often a process without work checks that it still has a parent.
const IDLE: Duration = Duration::from_secs(5);

/// Milliseconds since 1970, the clock that the gateway shares.
pub fn now() -> u64 {
    SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_millis() as u64
}

/// Ends the process when a filter runs past its deadline: nothing else can stop it.
pub struct Watchdog {
    state: Arc<State>,
    thread: Thread,
}

struct State {
    /// When the current filter has to be over, or 0.
    deadline: AtomicU64,
    /// When the thread looks at the deadline again, or 0 while it is awake. Waking it up
    /// costs more than most filters: it is only done when it would come too late.
    wakes: AtomicU64,
}

/// Forbids the image that Linux writes of a process that crashes: it would hold the document
/// of a client, and take seconds during which the process answers nobody.
pub fn forbid_core_dumps() -> io::Result<()> {
    Ok(set_dumpable_behavior(DumpableBehavior::NotDumpable)?)
}

impl Watchdog {
    /// `parent` is the process for which this one works.
    pub fn start(parent: u32) -> Self {
        let state = Arc::new(State { deadline: AtomicU64::new(0), wakes: AtomicU64::new(0) });
        let watched = state.clone();
        let thread = thread::spawn(move || watched.watch(parent)).thread().clone();
        Self { state, thread }
    }

    /// Runs `work`, which has to end before the deadline.
    pub fn limit<T>(&self, deadline: u64, work: impl FnOnce() -> T) -> T {
        self.state.deadline.store(deadline, SeqCst);
        if self.state.wakes.load(SeqCst) > deadline {
            self.thread.unpark();
        }
        let result = work();
        self.state.deadline.store(0, SeqCst);
        result
    }
}

impl State {
    fn watch(&self, parent: u32) {
        loop {
            match self.deadline.load(SeqCst) {
                0 => {
                    self.sleep(0, IDLE);
                    // A process whose parent died has nobody to serve.
                    if parent_id() != parent {
                        process::exit(0);
                    }
                }
                deadline if deadline <= now() => process::exit(TOO_LATE),
                deadline => self.sleep(deadline, Duration::from_millis(deadline.saturating_sub(now()))),
            }
        }
    }

    /// Sleeps, unless the deadline is no longer the one that this thread has seen.
    fn sleep(&self, seen: u64, time: Duration) {
        self.wakes.store(if seen == 0 { u64::MAX } else { seen }, SeqCst);
        if self.deadline.load(SeqCst) == seen {
            thread::park_timeout(time);
        }
        self.wakes.store(0, SeqCst);
    }
}
