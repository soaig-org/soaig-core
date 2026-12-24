//! Inspects requests with the OWASP Core Rule Set, for the plugin `waf` of the gateway.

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
