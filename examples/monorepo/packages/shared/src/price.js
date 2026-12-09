const format = (cents) => `$${(cents / 100).toFixed(2)}`;

const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

module.exports = { format, wait };
