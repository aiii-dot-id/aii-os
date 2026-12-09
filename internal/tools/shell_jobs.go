package tools

type LeftJobsReport struct {
	ReadEmpty  int
	ShowMember int
	NotKnown   int

	RefusedEmpty int
	Unended      int
}

type keepOutcome struct {
	retained, known bool

	atBound int

	unsent error
}
