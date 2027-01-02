package sheet

// htmlGroupRow describes the placement of a row's outline label. The data
// cell styles and the Excel outline remain owned by the document.
type htmlGroupRow struct {
	level  int
	header bool
	toggle bool
}

func (d *Document) htmlGroupRows(maxRow int) []htmlGroupRow {
	if len(d.Groups) == 0 || maxRow < 0 {
		return nil
	}
	rows := make([]htmlGroupRow, maxRow+1)
	for _, group := range d.ResolvedGroups() {
		for row := max(0, group.Start); row <= min(maxRow, group.End); row++ {
			if group.Level <= rows[row].level {
				continue
			}
			rows[row] = htmlGroupRow{
				level:  group.Level,
				header: row <= group.HeaderEnd,
				toggle: row == group.Start && group.HeaderEnd < group.End,
			}
		}
	}
	return rows
}

func (r htmlGroupRow) padding() int {
	const base, levelStep, foldWidth = 6, 16, 22
	depth := r.level
	if r.header {
		depth--
	}
	padding := base + depth*levelStep
	if !r.toggle {
		padding += foldWidth
	}
	return padding
}
