package demo

import (
	"sort"
	"time"
)

// story fills the world: the chats and who is in them, then what was said.
// The order matters: a message names its sender by member row, so every
// chat and member exists before the first message.
func (w *world) story() {
	w.groupJID = map[string]string{}
	gs := groups()

	// Group chats, you first (you are an admin and an active member of each).
	for _, g := range gs {
		w.groupJID[g.key] = g.jid
		w.newChat(g.key, g.jid, g.name, w.now.AddDate(0, 0, -g.created), true, g.archived, g.unread)
		w.member(g.key, you, true, true)
		for _, p := range g.members {
			w.member(g.key, p, false, true)
		}
	}
	// People who asked to join the writers' circle and are not in yet.
	for _, p := range []person{amara, luca, henrik, sofia} {
		w.member("g2", p, false, false)
	}

	// Direct chats. A name is stored for people in the address book only, as
	// WhatsApp does; the others are named by what they call themselves.
	unread := map[string]int{maya.phone: 2, jonas.phone: -1, henrik.phone: 1, amara.phone: 1}
	for _, p := range []person{maya, tomas, priya, jonas, chloe, ravi, elena, oliver, amara, luca, henrik} {
		name := ""
		if p.book {
			name = p.name
		}
		w.newChat("dm:"+p.phone, p.jid(), name, w.now.AddDate(0, 0, -70), false, false, unread[p.phone])
	}
	w.newChat("bc", broadcastJID, "Retreat updates", w.now.AddDate(0, 0, -30), false, true, 0)
	w.newChat("ch", channelJID, "Daily Peaks", w.now.AddDate(0, 0, -200), false, false, 0)

	// What people call themselves, for the ones who are not in the address book.
	for i, p := range []person{amara, luca, sofia, henrik, mei} {
		w.exec(`INSERT INTO ZWAPROFILEPUSHNAME (Z_PK, ZJID, ZPUSHNAME) VALUES (?, ?, ?)`, i+1, p.lidJID(), p.name)
	}

	them := func(p person, d, hh, mm int, text string) { w.say("dm:"+p.phone, w.ago(d, hh, mm), &p, text) }
	mine := func(p person, d, hh, mm int, text string) { w.say("dm:"+p.phone, w.ago(d, hh, mm), nil, text) }
	in := func(key string, d, hh, mm int, by *person, text string) { w.say(key, w.ago(d, hh, mm), by, text) }
	f := fillers

	// A reply you owe, and a draft waiting for it.
	mine(maya, 9, 14, 5, "Hi Maya, are you coming to the retreat in May?")
	them(maya, 9, 14, 20, "Yes! Count me in 🙂")
	them(maya, 2, 18, 40, "Can you send me the venue list before Friday? I want to book the train.")

	// A message that has had no answer for five days (a follow-up).
	mine(tomas, 20, 18, 0, "Great seeing you at the market!")
	them(tomas, 20, 18, 30, "You too! Let's do a hike soon.")
	mine(tomas, 5, 10, 15, "Hi Tomás, we're planning a weekend hike on the 17th. Interested?")

	// A promise you have not kept yet.
	them(priya, 6, 9, 20, "Could you send the invoice for the deposit?")
	mine(priya, 6, 9, 30, "Sure, I'll send you the invoice tomorrow.")

	// Marked unread by hand, with a picture.
	mine(jonas, 10, 12, 0, "Great meeting you at the hut!")
	them(jonas, 10, 12, 30, "Likewise! Send me the trail map when you can.")
	w.photo("dm:"+jonas.phone, w.ago(3, 20, 5), &jonas, "The ridge at sunrise")

	// A snooze that ended yesterday.
	them(chloe, 14, 11, 0, "Can we talk after the holidays?")
	mine(chloe, 14, 11, 5, "Of course, ping me then.")

	// Old conversations: they fill the chat list and never need you.
	mine(ravi, 62, 10, 0, "Thanks for the intro to the guesthouse!")
	them(ravi, 61, 18, 0, "Anytime 🙂")
	them(elena, 47, 20, 10, "Loved the book pick!")
	mine(elena, 47, 20, 20, "Glad you liked it 🙂")
	them(elena, 46, 9, 0, "Next month?")
	mine(oliver, 70, 15, 0, "Thanks for the loan of the ladder!")
	them(oliver, 70, 15, 20, "No problem!")

	// Mountain Writers Circle: people waiting to be let in, in four states.
	w.ask("g2", w.ago(9, 11, 30), mei)
	w.ask("g2", w.ago(7, 10, 0), amara)
	w.ask("g2", w.ago(5, 8, 45), luca)
	w.ask("g2", w.ago(2, 21, 50), henrik)
	w.ask("g2", w.ago(1, 13, 20), sofia)
	// Amara was asked for a link and answered with two.
	mine(amara, 5, 10, 0, "Hi Amara, thanks for asking to join Mountain Writers Circle. Could you share a link to your writing before I add you?")
	them(amara, 1, 8, 50, "Of course! Here's my site: https://amara-okafor.example/writing and a recent piece: https://example.org/essays/slow-mountains")
	// Luca was asked four days ago and has not answered.
	mine(luca, 4, 12, 0, "Hi Luca, thanks for asking to join Mountain Writers Circle. Could you share a link to your writing before I add you?")
	// Henrik wrote first, with a link; nobody has answered him.
	them(henrik, 2, 21, 55, "Hello! A friend recommended the circle. My portfolio: https://henrik-aalto.example/portfolio")

	// Alpine Retreat 2027: a mention of you that is still open.
	in("g1", 12, 9, 0, nil, "Welcome, everyone! This is where we plan the May retreat: dates, travel, rooms.")
	in("g1", 12, 9, 12, &maya, "So excited 🙌")
	in("g1", 12, 10, 30, &tomas, "Is there a train option from the north?")
	in("g1", 11, 8, 15, nil, "Yes, there's a direct line to the valley station, about 40 minutes by shuttle.")
	in("g1", 9, 19, 2, &f[0], "Anyone sharing a room? I'm happy to double up.")
	in("g1", 9, 19, 20, &priya, "Me! Put me down for a double.")
	in("g1", 6, 12, 44, nil, "Poll is open: 17–20 May or 24–27 May. Please vote by Sunday.")
	in("g1", 5, 18, 30, &f[1], "17–20 works best for me.")
	in("g1", 5, 21, 10, &f[2], "Same, 17–20 please.")
	in("g1", 3, 8, 5, nil, "17–20 May it is. I'll confirm with the venue this week.")
	in("g1", 1, 16, 20, &maya, "@"+you.phone+" can you confirm the dates with the venue? I'd like to book trains.")
	in("g1", 1, 16, 45, &f[3], "+1 to confirming soon, flights are going up.")
	in("g1", 0, 9, 15, &f[4], "Just booked my flight ✈️")

	// The other groups.
	in("g2", 20, 10, 0, nil, "Welcome to the Circle! Share a piece, a paragraph or a question once a week.")
	in("g2", 14, 9, 0, nil, "This week's prompt: write about a first snowfall.")
	in("g2", 13, 20, 15, &f[6], "Here's my piece for this week.")
	in("g2", 7, 9, 0, nil, "New prompt: a door you never opened.")
	in("g2", 6, 21, 30, &f[9], "Loved the images in the last paragraph, Yuki.")
	in("g2", 2, 9, 0, nil, "This week: describe a sound you can hear right now.")
	in("g3", 12, 19, 10, nil, "I'm in for the ridge walk.")
	in("g3", 9, 8, 30, &f[10], "Who's up for the ridge walk on the 17th? Meeting at the trailhead at 8.")
	in("g4", 21, 20, 0, nil, "Sounds good, I'll order the book.")
	in("g4", 20, 20, 30, &elena, "Next book: the one about glaciers?")
	in("g5", 33, 18, 0, nil, "Thanks for the heads-up.")
	in("g5", 31, 17, 45, &oliver, "Bins go out tomorrow!")
	w.say("bc", w.ago(5, 17, 0), nil, "Dates are set: 17–20 May. Details soon.")
	w.exec(`INSERT INTO ZWAMESSAGE (Z_PK, ZCHATSESSION, ZISFROMME, ZMESSAGEDATE, ZFROMJID, ZTEXT, ZMESSAGETYPE, ZSTANZAID)
		VALUES (?, ?, 0, ?, ?, ?, 0, ?)`, w.nextMsg+1, w.chat["ch"], apple(w.ago(1, 7, 30)), channelJID, "Cloud inversion over the valley this morning.", "DEMOCH1")
	w.nextMsg++
	w.lastAt[w.chat["ch"]], w.lastTxt[w.chat["ch"]] = w.ago(1, 7, 30), "Cloud inversion over the valley this morning."

	w.chatter()
	w.finish()
}

// chatter is small talk in the busy groups, a few lines a day, so the chart
// on the Overview has a shape. It never speaks as you in the retreat group
// after the open mention, and it leaves the quiet groups as scripted.
func (w *world) chatter() {
	lines := map[string][]string{
		"g1": {"Thanks!", "Sounds good to me", "Can someone share the packing list?", "Looking forward to it", "I'll bring snacks 🍫",
			"Does anyone have a spare sleeping bag?", "Great, thank you", "👍", "Is the sauna included?", "Noted"},
		"g2": {"Loved this one, especially the second paragraph.", "Here's my piece for this week", "Thanks for the feedback!",
			"The last line is beautiful.", "Anyone free for a call on Thursday?", "Beautiful.", "Reading this on the train, lovely."},
		"g3": {"Weather looks good on Saturday", "I'll drive, 3 seats free", "Photos from last time are up", "Boots or trail shoes?"},
	}
	gs := map[string]group{}
	for _, g := range groups() {
		gs[g.key] = g
	}
	for d := 0; d <= 30; d++ {
		for _, key := range []string{"g1", "g2", "g3"} {
			n := 0
			switch key {
			case "g1":
				n = 2 + w.rnd(6)
			case "g2":
				n = 1 + w.rnd(4)
			case "g3":
				if d >= 10 {
					n = w.rnd(2)
				}
			}
			if key == "g2" && d < 3 { // the last scripted line there is the prompt two days ago
				n = 0
			}
			for i := 0; i < n; i++ {
				t := w.ago(d, 8+w.rnd(14), w.rnd(60))
				if t.After(w.now.Add(-30 * time.Minute)) {
					continue
				}
				members := gs[key].members
				by := members[w.rnd(len(members))]
				text := lines[key][w.rnd(len(lines[key]))]
				w.say(key, t, &by, text)
			}
		}
	}
}

// finish writes what a chat says about its last message.
func (w *world) finish() {
	pks := make([]int64, 0, len(w.lastAt))
	for pk := range w.lastAt {
		pks = append(pks, pk)
	}
	sort.Slice(pks, func(i, j int) bool { return pks[i] < pks[j] }) // a map has no order, a file must
	for _, pk := range pks {
		t := w.lastAt[pk]
		w.exec(`UPDATE ZWACHATSESSION SET ZLASTMESSAGEDATE = ?, ZLASTMESSAGETEXT = ? WHERE Z_PK = ?`, apple(t), w.lastTxt[pk], pk)
	}
}
