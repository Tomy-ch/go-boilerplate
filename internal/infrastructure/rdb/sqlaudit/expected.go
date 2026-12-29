package sqlaudit

import "cmp"

const (
	statementItems = 2
	unnamedQuery   = "unknown"
)

func expectedItems(shapes map[string]string, sub SubCaseSpec) []item {
	var items []item
	for _, op := range sub.Ops {
		if op.ParentName != "" {
			op.QueryName = cmp.Or(op.QueryName, unnamedQuery)
		}
		base := Event{Attempt: op.Attempt, TxSeq: op.TxSeq, ConnSeq: op.ConnSeq, OpSeq: op.OpSeq}
		items = append(items, expectedStatement(shapes, base, op.StatementSpec)...)
		items = append(items, expectedPrepare(shapes, base, op)...)
		if op.Tx != "" {
			end := base
			end.Kind = op.Tx
			items = append(items, expectedEvent(end))
		}
		items = append(items, expectedSpan(op))
		notices := defaultNotices
		if op.EndNotices != nil {
			notices = *op.EndNotices
		}
		items = append(items, item{
			key: itemKey{group: groupNotice, op: op.OpSeq, kind: "endNotice"}, fields: map[string]any{"count": notices},
		})
		if op.ConnectionError != nil {
			lost := *op.ConnectionError
			lost.OpSeq = op.OpSeq
			items = append(items, connectionItem(lost))
		}
		for _, b := range op.Batch {
			each := base
			each.BatchSeq = b.BatchSeq
			items = append(items, expectedStatement(shapes, each, b.StatementSpec)...)
			if !b.NoSpan {
				items = append(items, spanItem(Span{
					OpSeq: op.OpSeq, BatchSeq: b.BatchSeq, Kind: SpanBatchQuery, Parent: ParentOp, Ended: true,
				}))
			}
		}
	}
	return items
}

func expectedStatement(shapes map[string]string, base Event, s StatementSpec) []item {
	call, result := base, base
	call.Kind, call.SQLShape, call.BindCount, call.QueryName = KindCall, shapes[s.Shape], s.Bind, s.QueryName
	result.Kind, result.Outcome, result.SQLState = KindResult, s.Outcome, s.SQLState
	result.RowsAffected, result.RowsReturned, result.BusinessCount = s.RowsAffected, s.RowsReturned, s.BusinessCount

	items := make([]item, 0, statementItems+len(s.Evidence)+len(s.OptionalEvidence))
	items = append(items, expectedEvent(call), expectedEvent(result))
	for _, evidence := range s.Evidence {
		reached := base
		reached.Kind, reached.Evidence = KindReached, evidence
		items = append(items, expectedEvent(reached))
	}
	for _, evidence := range s.OptionalEvidence {
		reached := base
		reached.Kind, reached.Evidence = KindReached, evidence
		it := expectedEvent(reached)
		it.optional = true
		items = append(items, it)
	}
	return items
}

func expectedSpan(op OpSpec) item {
	span := Span{OpSeq: op.OpSeq, Kind: SpanOp, Parent: ParentRequest, ParentName: op.ParentName, Ended: !op.SpanUnfinished}
	if op.ParentName != "" && op.ParentName != ParentRequest {
		span.Parent = ParentInRequest
	}
	it := spanItem(span)
	if op.ParentName == "" {
		it.fields["parentName"] = anyValue
	}
	return it
}

func expectedPrepare(shapes map[string]string, base Event, op OpSpec) []item {
	if op.Prepare == "" {
		return nil
	}
	e := base
	e.Kind, e.SQLShape, e.Outcome = KindPrepare, shapes[cmp.Or(op.PrepareShape, op.Shape)], op.Prepare
	optional := op.Prepare == prepareAny
	if optional {
		e.Outcome = OutcomeOK
	}
	if op.Prepare == OutcomeError {
		e.SQLState = op.SQLState
	}
	event := expectedEvent(e)
	span := spanItem(Span{OpSeq: op.OpSeq, Kind: SpanPrepare, Parent: ParentOp, Ended: true})
	event.optional, span.optional = optional, optional
	event.pair, span.pair = &span.key, &event.key
	return []item{event, span}
}

func expectedEvent(e Event) item {
	it := eventItem(e)
	it.fields["owner"] = true
	if e.ConnSeq == unspecifiedConn {
		it.fields["connSeq"] = anyValue
	}
	if e.QueryName == "" {
		it.fields["queryName"] = anyValue
	}
	return it
}
