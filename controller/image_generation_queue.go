package controller

import (
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	imageGlobalLimit       = 10
	imageUserLimit         = 5
	imageGlobalQueueLimit  = 1000
	imageUserQueueLimit    = 20
	imageSchedulerInterval = 20 * time.Millisecond
)

var (
	errImageQueueFull     = errors.New("image generation queue is full")
	errImageUserQueueFull = errors.New("your image generation queue is full")
	defaultImageQueue     = newImageGenerationQueue()
)

type imageGenerationJob struct {
	id     string
	userID int
	count  int
	ready  chan struct{}
	done   bool
	state  string
	queued time.Time
	update time.Time
}

type imageGenerationQueue struct {
	mu            sync.Mutex
	users         map[int][]*imageGenerationJob
	activeUsers   []int
	activeSet     map[int]bool
	nextUser      int
	totalQueued   int
	globalHistory []time.Time
	userHistory   map[int][]time.Time
	jobs          map[string]*imageGenerationJob
	wake          chan struct{}
}

func newImageGenerationQueue() *imageGenerationQueue {
	queue := &imageGenerationQueue{
		users:       make(map[int][]*imageGenerationJob),
		activeSet:   make(map[int]bool),
		userHistory: make(map[int][]time.Time),
		jobs:        make(map[string]*imageGenerationJob),
		wake:        make(chan struct{}, 1),
	}
	go queue.run()
	return queue
}

func (queue *imageGenerationQueue) acquire(queueID string, userID, count int) (string, string, error) {
	if count < 1 {
		count = 1
	}
	if count > imageUserLimit {
		return "", "", errImageUserQueueFull
	}

	now := time.Now()
	if _, err := uuid.Parse(queueID); err != nil {
		queueID = uuid.NewString()
	}
	queue.mu.Lock()
	if existing, exists := queue.jobs[queueID]; exists {
		if existing.userID != userID {
			queue.mu.Unlock()
			return "", "", errImageQueueFull
		}
		if existing.state == "admitted" {
			delete(queue.jobs, queueID)
			queue.mu.Unlock()
			return queueID, "admitted", nil
		}
		queue.mu.Unlock()
		return queueID, existing.state, nil
	}
	job := &imageGenerationJob{id: queueID, userID: userID, count: count, ready: make(chan struct{}), state: "queued", queued: now, update: now}
	if queue.totalQueued >= imageGlobalQueueLimit {
		queue.mu.Unlock()
		return "", "", errImageQueueFull
	}
	if len(queue.users[userID]) >= imageUserQueueLimit {
		queue.mu.Unlock()
		return "", "", errImageUserQueueFull
	}
	queue.users[userID] = append(queue.users[userID], job)
	queue.jobs[job.id] = job
	queue.totalQueued++
	if !queue.activeSet[userID] {
		queue.activeSet[userID] = true
		queue.activeUsers = append(queue.activeUsers, userID)
	}
	queue.mu.Unlock()
	queue.notify()
	return job.id, "queued", nil
}

func (queue *imageGenerationQueue) userSummary(userID int, serviceOnline bool) imageQueueStatus {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	state := "available"
	if !serviceOnline {
		state = "service_unavailable"
	} else if len(queue.users[userID]) > 0 {
		state = "queued"
	}
	return imageQueueStatus{State: state, UserQueued: len(queue.users[userID]), GlobalQueued: queue.totalQueued, ServiceOnline: serviceOnline, UpdatedAt: time.Now()}
}

type imageQueueStatus struct {
	QueueID       string    `json:"queue_id"`
	State         string    `json:"state"`
	ImageCount    int       `json:"image_count"`
	UserPosition  int       `json:"user_position"`
	UserQueued    int       `json:"user_queued"`
	GlobalQueued  int       `json:"global_queued"`
	ServiceOnline bool      `json:"service_online"`
	QueuedAt      time.Time `json:"queued_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func (queue *imageGenerationQueue) status(userID int, queueID string, serviceOnline bool) (imageQueueStatus, bool) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	job, ok := queue.jobs[queueID]
	if !ok || job.userID != userID {
		return imageQueueStatus{}, false
	}
	position := 0
	for index, queued := range queue.users[userID] {
		if queued == job {
			position = index + 1
			break
		}
	}
	state := job.state
	if !serviceOnline && state == "queued" {
		state = "service_unavailable"
	}
	return imageQueueStatus{QueueID: job.id, State: state, ImageCount: job.count, UserPosition: position, UserQueued: len(queue.users[userID]), GlobalQueued: queue.totalQueued, ServiceOnline: serviceOnline, QueuedAt: job.queued, UpdatedAt: job.update}, true
}

func (queue *imageGenerationQueue) run() {
	ticker := time.NewTicker(imageSchedulerInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
		case <-queue.wake:
		}
		queue.dispatch(time.Now())
	}
}

func (queue *imageGenerationQueue) notify() {
	select {
	case queue.wake <- struct{}{}:
	default:
	}
}

func (queue *imageGenerationQueue) dispatch(now time.Time) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	queue.pruneHistory(now)
	if len(queue.activeUsers) == 0 || len(queue.globalHistory) >= imageGlobalLimit {
		return
	}

	checked := 0
	for checked < len(queue.activeUsers) && len(queue.activeUsers) > 0 {
		if queue.nextUser >= len(queue.activeUsers) {
			queue.nextUser = 0
		}
		userID := queue.activeUsers[queue.nextUser]
		jobs := queue.users[userID]
		if len(jobs) == 0 {
			queue.removeActiveUser(queue.nextUser, userID)
			continue
		}
		job := jobs[0]
		globalCapacity := imageGlobalLimit - len(queue.globalHistory)
		userCapacity := imageUserLimit - len(queue.userHistory[userID])
		if job.count <= globalCapacity && job.count <= userCapacity {
			queue.users[userID] = jobs[1:]
			queue.totalQueued--
			for range job.count {
				queue.globalHistory = append(queue.globalHistory, now)
				queue.userHistory[userID] = append(queue.userHistory[userID], now)
			}
			job.done = true
			job.state = "admitted"
			job.update = now
			close(job.ready)
			if len(queue.users[userID]) == 0 {
				queue.removeActiveUser(queue.nextUser, userID)
			} else {
				queue.nextUser = (queue.nextUser + 1) % len(queue.activeUsers)
			}
			return
		}
		queue.nextUser = (queue.nextUser + 1) % len(queue.activeUsers)
		checked++
	}
}

func (queue *imageGenerationQueue) pruneHistory(now time.Time) {
	queue.globalHistory = pruneImageTimes(queue.globalHistory, now.Add(-time.Second))
	for userID, history := range queue.userHistory {
		history = pruneImageTimes(history, now.Add(-time.Minute))
		if len(history) == 0 {
			delete(queue.userHistory, userID)
		} else {
			queue.userHistory[userID] = history
		}
	}
}

func pruneImageTimes(history []time.Time, cutoff time.Time) []time.Time {
	first := 0
	for first < len(history) && !history[first].After(cutoff) {
		first++
	}
	return history[first:]
}

func (queue *imageGenerationQueue) cancel(job *imageGenerationJob) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	if job.done {
		return
	}
	job.state = "expired"
	job.update = time.Now()
	jobs := queue.users[job.userID]
	for index, queued := range jobs {
		if queued != job {
			continue
		}
		queue.users[job.userID] = append(jobs[:index], jobs[index+1:]...)
		queue.totalQueued--
		break
	}
	if len(queue.users[job.userID]) == 0 {
		for index, userID := range queue.activeUsers {
			if userID == job.userID {
				queue.removeActiveUser(index, userID)
				break
			}
		}
	}
}

func (queue *imageGenerationQueue) removeActiveUser(index, userID int) {
	delete(queue.users, userID)
	delete(queue.activeSet, userID)
	queue.activeUsers = append(queue.activeUsers[:index], queue.activeUsers[index+1:]...)
	if len(queue.activeUsers) == 0 || queue.nextUser >= len(queue.activeUsers) {
		queue.nextUser = 0
	}
}
