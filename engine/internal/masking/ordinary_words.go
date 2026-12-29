package masking

import "strings"

// Keep this list sorted. Use words for software and transactions.
// Leave out names, places and judgments about people. An addition
// changes what can reach a copy, so review DefaultsVersion too.
const ordinaryWordList = `
accept accepted accepting access activate activated activation active add added admin
administrator annual annually api append approval approve approved archive archived archiving
assign assigned assigning asynchronous attachment authenticate authenticated authentication
authorization authorize authorized automated automatic automatically available awaiting browser
cached cancel canceled cancellation cancelled capture captured checkout cleanup cleared clicked
closed closing compact complete completed completion configured confirm confirmation confirmed
connect connected connecting connection console contactless continue contributor copied copy
create created creating creation credit custom customized deactivate deactivated debit debug
deferred delete deleted deleting deletion deliver delivered delivery deployed deploying
deployment desktop digital disconnect disconnected dispatch dispatched display download
downloaded downloading draft duplicate edit edited editing editor email enable enabled
encrypted error event expedited export exported exporting express failed fallback false fetch
fetched filter filtered finalize finalized finished fulfilled fulfillment generate generated
grouped hourly import imported importing inactive inbox incomplete info information
initialize initialized initializing install installed instant internal inventory invoice
invoiced invoicing linked loading locked login logout message moderator monthly
none notification notifications notified notify offline online open opened opening operator
optional ordered other overridden oversized packed paid partial partially paused
payment pending pickup plus posted premium prepaid preview priority private pro process
processed processing provisional public publish published publishing push quarterly queue
queued receive received recurring redirect redirected refresh refreshed refund refundable
refunded refunding registered regular remote renew renewed request requested required reset
response restart restarted restore restored retry retrying returned running save saved schedule
scheduled selected send sending sent settings shipped shipping show sign signup skipped sms
sort sorted started starting stopped stored submit submitted subscribe subscribed subscription
successful sync synced syncing system team temporary timeout transfer transferred unavailable
unconfirmed unfulfilled unknown unlocked unpublished unread unsubscribe unsubscribed
update updated updating upgrade upgraded upload uploaded uploading urgent valid validated
validation verified verify viewer visible voided waiting warning web webhook yearly
`

// These can also be names or places. Neither list includes unpaid or
// overdue, which can describe a person's financial trouble.
const categoryWordList = `
bank bill card cash free guest mark member mobile owner page user view
`

const priorityWordList = " high highest low lowest medium"

var ordinaryWords = setOf(ordinaryWordList)
var wordsInCategories = setOf(ordinaryWordList + categoryWordList)
var wordsInPriorities = setOf(ordinaryWordList + categoryWordList + priorityWordList)

// State and unit can be part of an address. A provider or a source
// can be a person. A level can be a finding about one, as in
// glucose_level. None of them qualify, even after another word.
var categoryEndings = setOf(`action category channel event format frequency interval kind
method mode plan priority role stage status tier type`)

func wordsForColumn(column string) map[string]bool {
	name := snakeName(column)
	last := name[strings.LastIndexByte(name, '_')+1:]
	if last == "priority" {
		return wordsInPriorities
	}
	if categoryEndings[last] {
		return wordsInCategories
	}
	return ordinaryWords
}

// A column keeps its words only when each word of its own name is known.
// An unknown one, as in diabetes_status, can name a private subject that
// no list of private words has.
var columnWords = setOf(ordinaryWordList + categoryWordList + `
account app audit batch billing booking branch build bus campaign carrier cart channel charge client collection comment
connector content currency current customer default delivery deployment device discount document
environment external feature file final flow folder initial item job label lane language last
layout line load locale log main media new next object old order organization package parcel parent payout plan
platform post previous primary product project provider purchase quote reference region report resource return
route rule run sale secondary seat segment service session settlement shipment source state step stock
storage sub supplier target task template theme thread ticket timezone trace transaction trip unit usage
variant vehicle vendor version visibility warehouse worker workflow workspace
action category event format frequency interval kind method mode priority role stage status tier type
`)

func knownColumnName(name string) bool {
	return knownName(name, nil)
}

func knownName(name string, extra map[string]bool) bool {
	words := nameWords(name)
	for _, word := range words {
		singular := singularize(word)
		if !extra[word] && !extra[singular] && !columnWords[word] && !columnWords[singular] {
			return false
		}
	}
	return len(words) > 0
}

// Postgres folds an unquoted PaymentMethod into paymentmethod.
func nameWords(name string) []string {
	words := strings.FieldsFunc(snakeName(name), func(r rune) bool { return r == '_' || '0' <= r && r <= '9' })
	for index, word := range words {
		if columnWords[word] || columnWords[singularize(word)] {
			continue
		}
		for i := 3; i <= len(word)-3; i++ {
			if canSplit(word[:i], word[i:]) {
				words[index] = word[:i]
				words = append(words, word[i:])
				break
			}
		}
	}
	return words
}

func canSplit(left, right string) bool {
	// Pro and state make prostate. Subworker names a person too.
	if left == "pro" || right == "pro" {
		return false
	}
	if left == "sub" && (personNames[right] || right == "worker" || right == "editor" || right == "administrator") {
		return false
	}
	return columnWords[left] && columnWords[right]
}
