{ if (NR == 1) { pw = $1; pc = $2; pr = $3; rc = $4 } else { if ($1 > mw) mw = $1; sc += $2; if ($3 > mr) mr = $3; if ($4 != 0 && rc == 0) rc = $4 } }
END { if (pr > mr) mr = pr; printf "%.2f %.2f %.2f %d\n", pw + mw, pc + sc, mr, rc }
