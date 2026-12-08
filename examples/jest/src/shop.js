const prices = { tea: 450, cake: 1200, bread: 700 };

const price = (code) => prices[code] ?? 0;

const total = (lines, discount) => Math.max(lines.reduce((sum, line) => sum + line, 0) - discount, 0);

module.exports = { price, total };
