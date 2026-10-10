//! Native, independent output management. Qt alone owns rendering scale.
pub mod config;
pub mod policy;
mod protocol;
mod worker;
pub use worker::start;
