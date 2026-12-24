//! Engine of the plugin data-mapper: runs jq filters on JSON documents.
//!
//! A filter may loop, or fill the memory, and nothing can stop it from inside. So it runs
//! in a process that can be lost: see `server` and `watchdog`.
mod filter;
mod json;
mod preview;
mod server;
mod watchdog;

pub use filter::{Failure, Filter, Mistake};
pub use preview::preview;
pub use server::{serve, work};
