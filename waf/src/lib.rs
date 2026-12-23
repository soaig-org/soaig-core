//! Inspects requests with the OWASP Core Rule Set, for the plugin `waf` of the gateway.
//! It answers the same messages on the same socket as the engine in Go, in `..`.

mod cache;
mod engine;
mod field;
mod limits;
mod pattern;
mod request;
mod rules;
mod server;

pub use engine::{Engine, Exception, Match, Settings, Verdict};
pub use request::Request;
pub use rules::Rule;
pub use server::serve;
