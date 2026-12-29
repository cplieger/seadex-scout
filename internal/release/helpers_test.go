package release

func classify(in *Input) Release { return NewReader(false).Classify(in) }
