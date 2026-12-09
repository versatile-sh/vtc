const { format } = require('../../../packages/shared/src/price');

const greet = (name, cents) => `Hello ${name}, you owe ${format(cents)}`;

module.exports = { greet };
